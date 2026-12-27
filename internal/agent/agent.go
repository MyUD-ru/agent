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
	"strings"
	"sync"
	"time"

	"github.com/MyUD-ru/agent/internal/endpoint"
	"github.com/MyUD-ru/agent/internal/protocol"
	"github.com/MyUD-ru/agent/internal/tunnel"
	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

const (
	defaultMinReconnect = time.Second
	defaultMaxReconnect = 5 * time.Minute
	defaultStableAfter  = 30 * time.Second
	maxControlBytes     = 1 << 20
)

// ErrUnauthorized means the hub rejected the agent token. The agent must not
// keep reconnecting with the same credentials.
var ErrUnauthorized = errors.New("agent credentials were rejected")

// Config describes one agent runtime.
type Config struct {
	WSURL      string
	Token      string
	Version    string
	Logger     *slog.Logger
	HTTPClient *http.Client

	MinReconnect time.Duration
	MaxReconnect time.Duration
	StableAfter  time.Duration
}

// Agent owns the reconnect loop and tunnel sessions. A single Agent may run
// for the lifetime of a service process.
type Agent struct {
	wsURL        string
	token        string
	version      string
	logger       *slog.Logger
	httpClient   *http.Client
	minReconnect time.Duration
	maxReconnect time.Duration
	stableAfter  time.Duration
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
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Agent{
		wsURL:        cfg.WSURL,
		token:        cfg.Token,
		version:      cfg.Version,
		logger:       logger,
		httpClient:   httpClient,
		minReconnect: cfg.MinReconnect,
		maxReconnect: cfg.MaxReconnect,
		stableAfter:  cfg.StableAfter,
	}, nil
}

// Run connects to the hub forever, reconnecting with exponential backoff.
// It returns context.Canceled when ctx is canceled and ErrUnauthorized when
// the token is rejected; the caller should stop and require a new login.
func (a *Agent) Run(ctx context.Context) error {
	delay := a.minReconnect
	for {
		started := time.Now()
		err := a.runOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			err = errors.New("connection closed")
		}
		if errors.Is(err, ErrUnauthorized) {
			return err
		}
		stable := time.Since(started) >= a.stableAfter
		if stable {
			delay = a.minReconnect
		}
		wait := jitter(delay)
		a.logger.Warn("agent connection ended; retrying",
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
}

func (a *Agent) runOnce(parentCtx context.Context) error {
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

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
			return fmt.Errorf("%w (HTTP %d)", ErrUnauthorized, resp.StatusCode)
		}
		if resp != nil {
			return fmt.Errorf("websocket handshake failed (HTTP %d): %w", resp.StatusCode, err)
		}
		return fmt.Errorf("websocket dial: %w", err)
	}
	defer wsConn.Close(websocket.StatusNormalClosure, "")

	netConn := websocket.NetConn(ctx, wsConn, websocket.MessageBinary)
	session, err := yamux.Server(netConn, yamuxConfig())
	if err != nil {
		return fmt.Errorf("yamux session: %w", err)
	}

	var wg sync.WaitGroup
	cleanup := func() {
		cancel()
		_ = session.Close()
		_ = wsConn.Close(websocket.StatusNormalClosure, "")
		wg.Wait()
	}
	defer cleanup()

	control, err := session.AcceptStreamWithContext(ctx)
	if err != nil {
		if parentCtx.Err() != nil {
			return parentCtx.Err()
		}
		return fmt.Errorf("accept control stream: %w", err)
	}
	if err := json.NewEncoder(control).Encode(protocol.Hello{
		Type:     protocol.TypeHello,
		Protocol: protocol.Version,
		Version:  a.version,
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
	}); err != nil {
		return fmt.Errorf("send hello: %w", err)
	}

	registry := tunnel.NewRegistry()
	handler := tunnel.NewHandler(registry, a.logger)
	controlErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := a.readControl(ctx, control, registry); err != nil {
			if ctx.Err() == nil {
				select {
				case controlErr <- err:
				default:
				}
				cancel()
			}
		}
	}()

	a.logger.Info("connected to hub")

	for {
		stream, err := session.AcceptStreamWithContext(ctx)
		if err != nil {
			select {
			case cerr := <-controlErr:
				if cerr != nil {
					return fmt.Errorf("control stream: %w", cerr)
				}
			default:
			}
			if parentCtx.Err() != nil {
				return parentCtx.Err()
			}
			return fmt.Errorf("accept data stream: %w", err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			handler.Serve(ctx, stream)
		}()
	}
}

func (a *Agent) readControl(ctx context.Context, stream net.Conn, registry *tunnel.Registry) error {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 0, 64<<10), maxControlBytes)
	encoder := json.NewEncoder(stream)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var envelope struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(line, &envelope); err != nil {
			a.logger.Warn("invalid control message", "error", err)
			continue
		}
		if envelope.Type != protocol.TypeConfig {
			a.logger.Debug("ignoring control message", "type", envelope.Type)
			continue
		}
		var cfg protocol.Config
		if err := json.Unmarshal(line, &cfg); err != nil {
			a.logger.Warn("invalid config message", "error", err)
			continue
		}
		if err := registry.Update(cfg.Targets); err != nil {
			a.logger.Warn("invalid target configuration", "revision", cfg.Revision, "error", err)
			continue
		}
		a.logger.Info("target configuration updated", "revision", cfg.Revision, "targets", registry.Len())
		if err := encoder.Encode(protocol.ConfigAck{
			Type:     protocol.TypeConfigAck,
			Revision: cfg.Revision,
		}); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 25 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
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
