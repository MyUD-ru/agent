package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/MyUD-ru/agent/internal/protocol"
)

const (
	defaultDialTimeout   = 10 * time.Second
	streamHeaderTimeout  = 10 * time.Second
	maxStreamHeaderBytes = 16 << 10
	streamIdleTimeout    = 5 * time.Minute
	halfCloseTimeout     = 30 * time.Second
)

// Handler serves hub-opened data streams. It only dials targets present in the
// current registry, so an authenticated hub cannot make the agent connect to
// addresses absent from its pushed configuration.
type Handler struct {
	registry    *Registry
	logger      *slog.Logger
	dialTimeout time.Duration
}

// NewHandler returns a stream handler backed by registry.
func NewHandler(registry *Registry, logger *slog.Logger) *Handler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Handler{
		registry:    registry,
		logger:      logger,
		dialTimeout: defaultDialTimeout,
	}
}

// Serve reads the stream's open header, dials its target and proxies bytes in
// both directions until both sides finish or ctx is canceled.
func (h *Handler) Serve(ctx context.Context, stream net.Conn) {
	defer stream.Close()
	targetID, reader, err := h.readOpen(ctx, stream)
	if err != nil {
		h.logger.Debug("Некорректный поток данных", "error", err)
		return
	}
	target, ok := h.registry.Lookup(targetID)
	if !ok {
		h.logger.Debug("Неизвестный сервис")
		return
	}
	dialer := net.Dialer{Timeout: h.dialTimeout, KeepAlive: 30 * time.Second}
	targetConn, err := dialer.DialContext(ctx, "tcp", target.Address)
	if err != nil {
		h.logger.Debug("Не удалось подключиться к сервису", "target_id", target.ID, "error", err)
		return
	}
	proxy(ctx, stream, targetConn, reader, streamIdleTimeout, halfCloseTimeout)
}

func (h *Handler) readOpen(ctx context.Context, stream net.Conn) (string, *bufio.Reader, error) {
	if err := stream.SetReadDeadline(time.Now().Add(streamHeaderTimeout)); err != nil {
		return "", nil, fmt.Errorf("set header deadline: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = stream.SetReadDeadline(time.Now()) })
	defer stop()
	reader := bufio.NewReaderSize(stream, 4<<10)
	line, err := readLineLimited(reader, maxStreamHeaderBytes)
	if err != nil {
		return "", nil, fmt.Errorf("read open header: %w", err)
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if err := stream.SetReadDeadline(time.Time{}); err != nil {
		return "", nil, fmt.Errorf("clear header deadline: %w", err)
	}
	var open protocol.Open
	if err := json.Unmarshal(bytes.TrimSpace(line), &open); err != nil {
		return "", nil, fmt.Errorf("decode open header: %w", err)
	}
	if open.Type != protocol.TypeOpen || open.TargetID == "" {
		return "", nil, errors.New("open header has wrong type or empty target id")
	}
	return open.TargetID, reader, nil
}

func readLineLimited(reader *bufio.Reader, max int) ([]byte, error) {
	var line []byte
	for {
		fragment, err := reader.ReadSlice('\n')
		if len(line)+len(fragment) > max {
			return nil, fmt.Errorf("header exceeds %d bytes", max)
		}
		line = append(line, fragment...)
		if err == nil {
			return line, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return nil, err
	}
}

func proxy(ctx context.Context, stream net.Conn, target net.Conn, fromStream io.Reader, idleTimeout, drainTimeout time.Duration) {
	started := time.Now()
	var lastActivity atomic.Int64
	results := make(chan error, 2)
	var wg sync.WaitGroup
	defer func() {
		// yamux Close is a half-close. Deadlines also unblock pending reads.
		_ = stream.SetDeadline(time.Now())
		_ = target.Close()
		wg.Wait()
	}()

	copySide := func(dst io.Writer, src io.Reader, closeWrite func() error) {
		writer := activityWriter{Writer: dst, started: started, lastActivity: &lastActivity}
		_, err := io.Copy(writer, src)
		if err == nil {
			err = closeWrite()
		}
		results <- err
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		copySide(target, fromStream, func() error { return closeWrite(target) })
	}()
	go func() {
		defer wg.Done()
		copySide(stream, target, stream.Close)
	}()

	timer := time.NewTimer(idleTimeout)
	defer timer.Stop()
	var drainDeadline time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-results:
			if err != nil || !drainDeadline.IsZero() {
				return
			}
			drainDeadline = time.Now().Add(drainTimeout)
			timer.Reset(min(drainTimeout, idleTimeout-time.Since(started)+time.Duration(lastActivity.Load())))
		case <-timer.C:
			wait := idleTimeout - time.Since(started) + time.Duration(lastActivity.Load())
			if !drainDeadline.IsZero() {
				wait = min(wait, time.Until(drainDeadline))
			}
			if wait <= 0 {
				return
			}
			timer.Reset(wait)
		}
	}
}

type activityWriter struct {
	io.Writer
	started      time.Time
	lastActivity *atomic.Int64
}

func (w activityWriter) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	if n > 0 {
		elapsed := int64(time.Since(w.started))
		for previous := w.lastActivity.Load(); elapsed > previous; previous = w.lastActivity.Load() {
			if w.lastActivity.CompareAndSwap(previous, elapsed) {
				break
			}
		}
	}
	return n, err
}

func closeWrite(conn net.Conn) error {
	if writer, ok := conn.(interface{ CloseWrite() error }); ok {
		return writer.CloseWrite()
	}
	return conn.Close()
}
