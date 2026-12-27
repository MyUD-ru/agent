// Package agent runs the long-lived outbound tunnel. It dials the hub's
// WebSocket only after pairing, carries yamux over it, receives the target
// list from the control stream, and serves hub-opened data streams.
//
// The agent has no inbound listener and never persists the target list.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MyUD-ru/agent/internal/endpoint"
	"github.com/MyUD-ru/agent/internal/metrics"
	"github.com/MyUD-ru/agent/internal/protocol"
	"github.com/MyUD-ru/agent/internal/tunnel"
	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"golang.org/x/time/rate"
)

const (
	defaultMinReconnect      = time.Second
	defaultMaxReconnect      = 5 * time.Minute
	defaultStableAfter       = 30 * time.Second
	defaultMetricsInterval   = 30 * time.Second
	maxControlBytes          = 1 << 20
	maxWebSocketMessageBytes = 1 << 20
	controlTimeout           = 15 * time.Second
	maxDataStreams           = 32
	maxTrackedStreams        = 2*maxDataStreams + 1
)

// ErrUnauthorized means the hub rejected the agent token. The agent must not
// keep reconnecting with the same credentials.
var ErrUnauthorized = errors.New("agent credentials were rejected")

// MetricsSource produces a host load summary. Collect may return a message
// without values when no metric is available; such reports are not sent.
type MetricsSource interface {
	Collect() protocol.Metrics
}

// Config describes one agent runtime.
type Config struct {
	WSURL      string
	Token      string
	Version    string
	Logger     *slog.Logger
	HTTPClient *http.Client

	OnConnectionChange func(connected bool)
	MetricsSource      MetricsSource
	MetricsInterval    time.Duration

	MinReconnect time.Duration
	MaxReconnect time.Duration
	StableAfter  time.Duration
}

// Agent owns the reconnect loop and tunnel sessions. A single Agent may run
// for the lifetime of a service process.
type Agent struct {
	wsURL              string
	token              string
	version            string
	logger             *slog.Logger
	httpClient         *http.Client
	minReconnect       time.Duration
	maxReconnect       time.Duration
	stableAfter        time.Duration
	metricsInterval    time.Duration
	metricsSource      MetricsSource
	onConnectionChange func(bool)
}

// New validates the runtime configuration.
func New(cfg Config) (*Agent, error) {
	if err := endpoint.ValidateWSURL(cfg.WSURL); err != nil {
		return nil, fmt.Errorf("invalid ws_url: %w", err)
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, fmt.Errorf("agent token is empty")
	}
	if cfg.MinReconnect <= 0 {
		cfg.MinReconnect = defaultMinReconnect
	}
	if cfg.MaxReconnect <= 0 {
		cfg.MaxReconnect = defaultMaxReconnect
	}
	if cfg.MaxReconnect < cfg.MinReconnect {
		cfg.MaxReconnect = cfg.MinReconnect
	}
	if cfg.StableAfter <= 0 {
		cfg.StableAfter = defaultStableAfter
	}
	if cfg.MetricsInterval <= 0 {
		cfg.MetricsInterval = defaultMetricsInterval
	}
	if cfg.MetricsSource == nil {
		cfg.MetricsSource = metrics.NewCollector()
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = defaultWebSocketHTTPClient()
	} else {
		clone := *httpClient
		httpClient = &clone
	}
	if httpClient.Timeout <= 0 {
		httpClient.Timeout = 30 * time.Second
	}
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Agent{
		wsURL:              cfg.WSURL,
		token:              cfg.Token,
		version:            cfg.Version,
		logger:             logger,
		httpClient:         httpClient,
		minReconnect:       cfg.MinReconnect,
		maxReconnect:       cfg.MaxReconnect,
		stableAfter:        cfg.StableAfter,
		metricsInterval:    cfg.MetricsInterval,
		metricsSource:      cfg.MetricsSource,
		onConnectionChange: cfg.OnConnectionChange,
	}, nil
}

// Run connects to the hub forever, reconnecting with exponential backoff.
// It returns context.Canceled when ctx is canceled and ErrUnauthorized when
// the token is rejected; the caller should stop and require a new login.
func (a *Agent) Run(ctx context.Context) error {
	// Establish the CPU baseline before the first connection so the first
	// report can already include processor usage.
	_ = a.metricsSource.Collect()
	delay := a.minReconnect
	a.reportConnection(false)
	for ctx.Err() == nil {
		readyFor, retryAfter, err := a.runOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			err = errors.New("connection closed")
		}
		if errors.Is(err, ErrUnauthorized) {
			return err
		}
		stable := readyFor >= a.stableAfter
		if stable {
			delay = a.minReconnect
		}
		wait := jitter(delay)
		if retryAfter > 0 {
			// Spread reconnects even when the hub sends the same Retry-After to every agent.
			wait = max(wait, retryAfter+jitter(min(retryAfter/10, 30*time.Second)))
		}
		a.logger.Warn("Связь с MyUD прервана, переподключаемся",
			"error", err,
			"retry_in", wait.Round(time.Millisecond),
		)
		if sleepErr := sleepContext(ctx, wait); sleepErr != nil {
			return sleepErr
		}
		if !stable {
			delay = nextDelay(delay, a.maxReconnect)
		}
	}
	return ctx.Err()
}

func (a *Agent) reportConnection(connected bool) {
	if a.onConnectionChange != nil {
		a.onConnectionChange(connected)
	}
}

func (a *Agent) runOnce(parentCtx context.Context) (readyFor, retryAfter time.Duration, err error) {
	ctx, cancel := context.WithCancelCause(parentCtx)
	defer cancel(nil)

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+a.token)
	headers.Set("User-Agent", "myud/"+a.version)

	wsConn, resp, err := websocket.Dial(ctx, a.wsURL, &websocket.DialOptions{
		HTTPClient:      a.httpClient,
		HTTPHeader:      headers,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return 0, 0, fmt.Errorf("%w (HTTP %d)", ErrUnauthorized, resp.StatusCode)
		}
		if resp != nil {
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
				retryAfter = retryAfterDelay(resp.Header.Get("Retry-After"), time.Now())
			}
			return 0, retryAfter, fmt.Errorf("websocket handshake failed (HTTP %d)", resp.StatusCode)
		}
		return 0, 0, fmt.Errorf("websocket dial: %w", err)
	}

	netConn := websocket.NetConn(ctx, wsConn, websocket.MessageBinary)
	wsConn.SetReadLimit(maxWebSocketMessageBytes)
	transport := &sessionTransport{Conn: netConn, ws: wsConn}
	session, err := yamux.Server(transport, yamuxConfig())
	if err != nil {
		_ = transport.Close()
		return 0, 0, fmt.Errorf("yamux session: %w", err)
	}

	var wg sync.WaitGroup
	var readyAt time.Time
	defer func() {
		endedAt := time.Now()
		cancel(nil)
		_ = session.Close()
		wg.Wait()
		if !readyAt.IsZero() {
			a.reportConnection(false)
			readyFor = endedAt.Sub(readyAt)
		}
	}()

	startup, stopStartup := context.WithTimeout(ctx, controlTimeout)
	control, err := session.AcceptStreamWithContext(startup)
	stopStartup()
	if err != nil {
		return 0, 0, fmt.Errorf("accept control stream: %w", err)
	}
	_ = control.SetReadDeadline(time.Now().Add(controlTimeout))
	writer := &controlWriter{conn: control}
	if err := writer.send(protocol.Hello{
		Type:     protocol.TypeHello,
		Protocol: protocol.Version,
		Version:  a.version,
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
	}); err != nil {
		return 0, 0, fmt.Errorf("send hello: %w", err)
	}

	registry := tunnel.NewRegistry()
	handler := tunnel.NewHandler(registry, a.logger)
	ready := make(chan struct{})
	var readyOnce sync.Once
	wg.Add(1)
	go func() {
		defer wg.Done()
		err := a.readControl(ctx, control, writer, registry, func() {
			readyAt = time.Now()
			a.logger.Info("Подключение к MyUD установлено")
			a.reportConnection(true)
			readyOnce.Do(func() { close(ready) })
		})
		cancel(fmt.Errorf("control stream: %w", err))
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := a.sendMetrics(ctx, writer, ready); err != nil && ctx.Err() == nil {
			cancel(fmt.Errorf("send metrics: %w", err))
		}
	}()

	active := make(chan struct{}, maxDataStreams)
	streamRate := rate.NewLimiter(32, 64)
	for {
		stream, err := session.AcceptStreamWithContext(ctx)
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				return 0, 0, cause
			}
			return 0, 0, fmt.Errorf("accept data stream: %w", err)
		}
		if !streamRate.Allow() || session.NumStreams() > maxTrackedStreams {
			return 0, 0, errors.New("hub exceeded the data stream limits")
		}
		select {
		case active <- struct{}{}:
		default:
			_ = stream.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-active }()
			handler.Serve(ctx, stream)
		}()
	}
}

func (a *Agent) readControl(ctx context.Context, stream net.Conn, writer *controlWriter, registry *tunnel.Registry, onReady func()) error {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 4<<10), maxControlBytes)
	messageRate := rate.NewLimiter(4, 8)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !messageRate.Allow() {
			return errors.New("hub exceeded the control message rate limit")
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var envelope struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &envelope); err != nil {
			a.logger.Warn("Некорректное управляющее сообщение", "error", err)
			continue
		}
		if envelope.Type != protocol.TypeConfig {
			a.logger.Debug("Неизвестный тип управляющего сообщения — пропускаем")
			continue
		}
		var cfg protocol.Config
		if err := json.Unmarshal(line, &cfg); err != nil {
			a.logger.Warn("Некорректное сообщение с настройками", "error", err)
			continue
		}
		if err := registry.Update(cfg.Targets); err != nil {
			a.logger.Warn("Некорректный список сервисов", "revision", cfg.Revision, "error", err)
			continue
		}
		a.logger.Info("Список сервисов обновлён", "revision", cfg.Revision, "targets", registry.Len())
		if err := writer.send(protocol.ConfigAck{
			Type:     protocol.TypeConfigAck,
			Revision: cfg.Revision,
		}); err != nil {
			return err
		}
		if onReady != nil {
			_ = stream.SetReadDeadline(time.Time{})
			onReady()
			onReady = nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

func writeControl(stream net.Conn, message any) error {
	_ = stream.SetWriteDeadline(time.Now().Add(controlTimeout))
	return json.NewEncoder(stream).Encode(message)
}

// controlWriter serializes control messages from the control reader (config
// acknowledgements) and the periodic metrics reporter.
type controlWriter struct {
	mu   sync.Mutex
	conn net.Conn
}

func (w *controlWriter) send(message any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return writeControl(w.conn, message)
}

// sendMetrics reports host load until the session ends. A report with no
// available values is skipped silently.
func (a *Agent) sendMetrics(ctx context.Context, writer *controlWriter, ready <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ready:
	}
	ticker := time.NewTicker(a.metricsInterval)
	defer ticker.Stop()
	for {
		summary := a.metricsSource.Collect()
		if summary.HasValues() {
			summary.Type = protocol.TypeMetrics
			if err := writer.send(summary); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// Close the underlying socket before yamux waits for its transport loops.
type sessionTransport struct {
	net.Conn
	ws *websocket.Conn
}

func (t *sessionTransport) Close() error {
	err := t.ws.CloseNow()
	_ = t.Conn.Close()
	return err
}

func retryAfterDelay(value string, now time.Time) time.Duration {
	const maxRetryAfter = 24 * time.Hour
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		return time.Duration(min(seconds, uint64(maxRetryAfter/time.Second))) * time.Second
	}
	if date, err := http.ParseTime(value); err == nil {
		return min(max(date.Sub(now), 0), maxRetryAfter)
	}
	return 0
}

func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 25 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
	cfg.AcceptBacklog = maxDataStreams
	cfg.StreamCloseTimeout = 10 * time.Second
	return cfg
}

func defaultWebSocketHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
