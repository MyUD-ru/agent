package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MyUD-ru/agent/internal/protocol"
	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

func TestAgentServesTargetsFromControlStream(t *testing.T) {
	t.Parallel()
	first := startEchoServer(t)
	second := startEchoServer(t)
	targets := []protocol.Target{
		{ID: "echo-1", Name: "first", Address: first},
		{ID: "echo-2", Name: "second", Address: second},
	}
	hub := newTestHub("test-token", targets)
	srv := httptest.NewTLSServer(http.HandlerFunc(hub.serve))
	defer srv.Close()

	var logs lockedBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	_, cancel, runErr := startTestAgent(t, srv, "test-token", 5*time.Second, logger)
	defer cancel()

	select {
	case <-hub.success:
	case err := <-hub.errCh:
		t.Fatalf("hub: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the tunnel round trips")
	}
	cancel()
	waitAgentStopped(t, runErr)
	if strings.Contains(logs.String(), "test-token") {
		t.Fatal("agent log contains the pairing token")
	}
}

func TestAgentRetriesTransientHandshake(t *testing.T) {
	t.Parallel()
	first := startEchoServer(t)
	second := startEchoServer(t)
	hub := newTestHub("test-token", []protocol.Target{
		{ID: "echo-1", Address: first},
		{ID: "echo-2", Address: second},
	})
	hub.failFirst = http.StatusServiceUnavailable
	srv := httptest.NewTLSServer(http.HandlerFunc(hub.serve))
	defer srv.Close()

	_, cancel, runErr := startTestAgent(t, srv, "test-token", 10*time.Millisecond, nil)
	defer cancel()
	select {
	case <-hub.success:
	case err := <-hub.errCh:
		t.Fatalf("hub: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for reconnect")
	}
	cancel()
	waitAgentStopped(t, runErr)
	if got := hub.attempts.Load(); got < 2 {
		t.Fatalf("hub attempts = %d, want at least 2", got)
	}
}

func TestAgentStopsOnRejectedCredentials(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	wsURL := "wss://" + strings.TrimPrefix(srv.URL, "https://") + "/agent/ws"
	ag, err := New(Config{
		WSURL:        wsURL,
		Token:        "test-token",
		Version:      "test",
		HTTPClient:   srv.Client(),
		MinReconnect: time.Second,
		MaxReconnect: time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- ag.Run(ctx) }()
	select {
	case err := <-errCh:
		if !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("Run error = %v, want ErrUnauthorized", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after 401")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("hub attempts = %d, want 1", got)
	}
}

func TestAgentSendsMetrics(t *testing.T) {
	t.Parallel()
	const token = "metrics-token"
	received := make(chan protocol.Metrics, 4)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent/ws" || r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			t.Errorf("accept websocket: %v", err)
			return
		}
		defer func() { _ = ws.CloseNow() }()
		session, err := yamux.Client(websocket.NetConn(r.Context(), ws, websocket.MessageBinary), testYamuxConfig())
		if err != nil {
			t.Errorf("yamux client: %v", err)
			return
		}
		defer func() { _ = session.Close() }()

		control, err := session.OpenStream()
		if err != nil {
			t.Errorf("open control stream: %v", err)
			return
		}
		encoder := json.NewEncoder(control)
		decoder := json.NewDecoder(control)
		if err := encoder.Encode(protocol.Config{Type: protocol.TypeConfig, Revision: 1}); err != nil {
			t.Errorf("send config: %v", err)
			return
		}
		var hello protocol.Hello
		if err := decodeWithDeadline(control, decoder, &hello, 5*time.Second); err != nil {
			t.Errorf("read hello: %v", err)
			return
		}
		if hello.Type != protocol.TypeHello || hello.Protocol != protocol.Version {
			t.Errorf("unexpected hello: %+v", hello)
			return
		}
		if err := readConfigAck(control, decoder, 1); err != nil {
			t.Errorf("read config ack: %v", err)
			return
		}
		for {
			var raw json.RawMessage
			if err := decodeWithDeadline(control, decoder, &raw, 5*time.Second); err != nil {
				return
			}
			var summary protocol.Metrics
			if err := json.Unmarshal(raw, &summary); err != nil {
				continue
			}
			if summary.Type != protocol.TypeMetrics {
				continue
			}
			select {
			case received <- summary:
			default:
			}
		}
	}))
	t.Cleanup(srv.Close)

	cpu := 12.5
	cores := 8
	load1 := 0.42
	memoryTotal := uint64(8 << 30)
	memoryAvailable := uint64(3 << 30)
	source := staticMetricsSource{summary: protocol.Metrics{
		CPUPercent:           &cpu,
		CPUCores:             &cores,
		Load1:                &load1,
		MemoryTotalBytes:     &memoryTotal,
		MemoryAvailableBytes: &memoryAvailable,
	}}
	wsURL := "wss://" + strings.TrimPrefix(srv.URL, "https://") + "/agent/ws"
	ag, err := New(Config{
		WSURL:           wsURL,
		Token:           token,
		Version:         "test",
		HTTPClient:      srv.Client(),
		MetricsSource:   source,
		MetricsInterval: 10 * time.Millisecond,
		MinReconnect:    time.Second,
		MaxReconnect:    time.Second,
		StableAfter:     time.Hour,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	errCh := make(chan error, 1)
	go func() { errCh <- ag.Run(ctx) }()

	for i := 0; i < 2; i++ {
		select {
		case got := <-received:
			if got.Type != protocol.TypeMetrics {
				t.Fatalf("message type = %q, want %q", got.Type, protocol.TypeMetrics)
			}
			if got.CPUPercent == nil || *got.CPUPercent != cpu {
				t.Fatalf("cpu_percent = %v, want %v", got.CPUPercent, cpu)
			}
			if got.CPUCores == nil || *got.CPUCores != cores {
				t.Fatalf("cpu_cores = %v, want %d", got.CPUCores, cores)
			}
			if got.MemoryTotalBytes == nil || *got.MemoryTotalBytes != memoryTotal {
				t.Fatalf("memory_total_bytes = %v, want %d", got.MemoryTotalBytes, memoryTotal)
			}
			if got.MemoryAvailableBytes == nil || *got.MemoryAvailableBytes != memoryAvailable {
				t.Fatalf("memory_available_bytes = %v, want %d", got.MemoryAvailableBytes, memoryAvailable)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for a metrics message")
		}
	}
	cancel()
	waitAgentStopped(t, errCh)
}

func TestAgentWaitsForRetryAfter(t *testing.T) {
	t.Parallel()
	request := make(chan struct{}, 2)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
		select {
		case request <- struct{}{}:
		default:
		}
	}))
	defer srv.Close()

	_, cancel, runErr := startTestAgent(t, srv, "test-token", time.Millisecond, nil)
	defer cancel()
	select {
	case <-request:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not attempt the handshake")
	}
	select {
	case <-request:
		t.Fatal("agent retried before Retry-After elapsed")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	waitAgentStopped(t, runErr)
}

func TestAgentRejectsStreamAboveCapacity(t *testing.T) {
	t.Parallel()
	checked := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		session, err := yamux.Client(websocket.NetConn(r.Context(), ws, websocket.MessageBinary), testYamuxConfig())
		if err != nil {
			t.Error(err)
			return
		}
		defer session.Close()

		control, err := session.OpenStream()
		if err != nil {
			t.Error(err)
			return
		}
		if err := json.NewEncoder(control).Encode(protocol.Config{Type: protocol.TypeConfig}); err != nil {
			t.Error(err)
			return
		}
		for i := 0; i < maxDataStreams; i++ {
			if _, err := session.OpenStream(); err != nil {
				t.Error(err)
				return
			}
		}
		extra, err := session.OpenStream()
		if err != nil {
			t.Error(err)
			return
		}
		_ = extra.SetReadDeadline(time.Now().Add(2 * time.Second))
		if read, err := extra.Read(make([]byte, 1)); read != 0 || err == nil {
			t.Errorf("extra stream read = (%d, %v), want a closed stream", read, err)
		}
		close(checked)
		<-session.CloseChan()
	}))
	defer srv.Close()

	_, cancel, runErr := startTestAgent(t, srv, "test-token", time.Hour, nil)
	defer cancel()
	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the hub to check the stream limit")
	}
	cancel()
	waitAgentStopped(t, runErr)
}

func TestNextDelay(t *testing.T) {
	t.Parallel()
	if got := nextDelay(time.Second, 5*time.Second); got != 2*time.Second {
		t.Fatalf("nextDelay = %s, want 2s", got)
	}
	if got := nextDelay(4*time.Second, 5*time.Second); got != 5*time.Second {
		t.Fatalf("nextDelay = %s, want 5s", got)
	}
	if got := nextDelay(5*time.Second, 5*time.Second); got != 5*time.Second {
		t.Fatalf("nextDelay = %s, want 5s", got)
	}
}

func TestJitterRange(t *testing.T) {
	t.Parallel()
	for i := 0; i < 200; i++ {
		got := jitter(time.Second)
		if got < 800*time.Millisecond || got > 1200*time.Millisecond {
			t.Fatalf("jitter = %s, want 800ms..1200ms", got)
		}
	}
}

func startTestAgent(t *testing.T, srv *httptest.Server, token string, minReconnect time.Duration, logger *slog.Logger) (context.Context, context.CancelFunc, <-chan error) {
	t.Helper()
	wsURL := "wss://" + strings.TrimPrefix(srv.URL, "https://") + "/agent/ws"
	ag, err := New(Config{
		WSURL:        wsURL,
		Token:        token,
		Version:      "test",
		Logger:       logger,
		HTTPClient:   srv.Client(),
		MinReconnect: minReconnect,
		MaxReconnect: minReconnect,
		StableAfter:  time.Hour,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- ag.Run(ctx)
	}()
	return ctx, cancel, errCh
}

func waitAgentStopped(t *testing.T, errCh <-chan error) {
	t.Helper()
	select {
	case err := <-errCh:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not stop")
	}
}

func startEchoServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}()
		}
	}()
	return listener.Addr().String()
}

type testHub struct {
	token   string
	targets []protocol.Target

	success     chan struct{}
	successOnce sync.Once
	errCh       chan error
	failFirst   int
	attempts    atomic.Int32
}

func newTestHub(token string, targets []protocol.Target) *testHub {
	return &testHub{
		token:   token,
		targets: targets,
		success: make(chan struct{}),
		errCh:   make(chan error, 4),
	}
}

func (h *testHub) serve(w http.ResponseWriter, r *http.Request) {
	if h.failFirst != 0 && h.attempts.Add(1) == 1 {
		http.Error(w, "temporarily unavailable", h.failFirst)
		return
	}
	if r.URL.Path != "/agent/ws" {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+h.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		h.fail(fmt.Errorf("accept websocket: %w", err))
		return
	}
	defer func() { _ = conn.Close(websocket.StatusNormalClosure, "") }()

	netConn := websocket.NetConn(r.Context(), conn, websocket.MessageBinary)
	session, err := yamux.Client(netConn, testYamuxConfig())
	if err != nil {
		h.fail(fmt.Errorf("yamux client: %w", err))
		return
	}
	defer func() { _ = session.Close() }()

	if err := h.runSession(session); err != nil {
		h.fail(err)
		return
	}
	h.successOnce.Do(func() { close(h.success) })
	<-session.CloseChan()
}

func (h *testHub) fail(err error) {
	select {
	case h.errCh <- err:
	default:
	}
}

func (h *testHub) runSession(session *yamux.Session) error {
	control, err := session.OpenStream()
	if err != nil {
		return fmt.Errorf("open control stream: %w", err)
	}
	controlEncoder := json.NewEncoder(control)
	controlDecoder := json.NewDecoder(control)
	if err := controlEncoder.Encode(protocol.Config{
		Type:     protocol.TypeConfig,
		Revision: 1,
		Targets:  h.targets,
	}); err != nil {
		return fmt.Errorf("send config: %w", err)
	}
	var hello protocol.Hello
	if err := decodeWithDeadline(control, controlDecoder, &hello, 5*time.Second); err != nil {
		return fmt.Errorf("read hello: %w", err)
	}
	if hello.Type != protocol.TypeHello || hello.Protocol != protocol.Version || hello.Version != "test" {
		return fmt.Errorf("unexpected hello: %+v", hello)
	}
	if err := readConfigAck(control, controlDecoder, 1); err != nil {
		return fmt.Errorf("read first config ack: %w", err)
	}

	if err := roundTrip(session, "echo-1", "hello from target 1"); err != nil {
		return err
	}
	if err := roundTrip(session, "echo-2", "hello from target 2"); err != nil {
		return err
	}
	if err := expectClosed(session, "missing-target"); err != nil {
		return err
	}

	// Replace the target list and verify that the old second target is gone.
	if err := controlEncoder.Encode(protocol.Config{
		Type:     protocol.TypeConfig,
		Revision: 2,
		Targets:  h.targets[:1],
	}); err != nil {
		return fmt.Errorf("send config revision 2: %w", err)
	}
	if err := readConfigAck(control, controlDecoder, 2); err != nil {
		return fmt.Errorf("read second config ack: %w", err)
	}
	if err := roundTrip(session, "echo-1", "after revision 2"); err != nil {
		return err
	}
	if err := expectClosed(session, "echo-2"); err != nil {
		return err
	}
	return nil
}

func roundTrip(session *yamux.Session, targetID, payload string) error {
	stream, err := session.OpenStream()
	if err != nil {
		return fmt.Errorf("open stream for %s: %w", targetID, err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return fmt.Errorf("set stream deadline: %w", err)
	}
	if err := json.NewEncoder(stream).Encode(protocol.Open{
		Type:     protocol.TypeOpen,
		TargetID: targetID,
	}); err != nil {
		return fmt.Errorf("write open header for %s: %w", targetID, err)
	}
	if _, err := stream.Write([]byte(payload)); err != nil {
		return fmt.Errorf("write payload for %s: %w", targetID, err)
	}
	if err := stream.Close(); err != nil {
		return fmt.Errorf("half-close stream for %s: %w", targetID, err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(stream, got); err != nil {
		return fmt.Errorf("read echo for %s: %w", targetID, err)
	}
	if string(got) != payload {
		return fmt.Errorf("echo for %s = %q, want %q", targetID, string(got), payload)
	}
	return nil
}

func expectClosed(session *yamux.Session, targetID string) error {
	stream, err := session.OpenStream()
	if err != nil {
		return fmt.Errorf("open stream for %s: %w", targetID, err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return fmt.Errorf("set stream deadline: %w", err)
	}
	if err := json.NewEncoder(stream).Encode(protocol.Open{
		Type:     protocol.TypeOpen,
		TargetID: targetID,
	}); err != nil {
		return fmt.Errorf("write open header for %s: %w", targetID, err)
	}
	buf := make([]byte, 1)
	n, err := stream.Read(buf)
	if n != 0 {
		return fmt.Errorf("target %s returned data: %q", targetID, string(buf[:n]))
	}
	if !errors.Is(err, io.EOF) {
		return fmt.Errorf("target %s read error = %v, want io.EOF", targetID, err)
	}
	return nil
}

// readConfigAck waits for the acknowledgement of revision while ignoring
// optional metrics messages that may be interleaved on the control stream.
func readConfigAck(stream *yamux.Stream, decoder *json.Decoder, revision uint64) error {
	for {
		var message struct {
			Type     string `json:"type"`
			Revision uint64 `json:"revision"`
		}
		if err := decodeWithDeadline(stream, decoder, &message, 5*time.Second); err != nil {
			return err
		}
		if message.Type == protocol.TypeMetrics {
			continue
		}
		if message.Type != protocol.TypeConfigAck || message.Revision != revision {
			return fmt.Errorf("unexpected control message: %+v", message)
		}
		return nil
	}
}

func decodeWithDeadline(stream *yamux.Stream, decoder *json.Decoder, value any, timeout time.Duration) error {
	if err := stream.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	defer func() { _ = stream.SetReadDeadline(time.Time{}) }()
	return decoder.Decode(value)
}

func testYamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	return cfg
}

type staticMetricsSource struct {
	summary protocol.Metrics
}

func (s staticMetricsSource) Collect() protocol.Metrics {
	return s.summary
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
