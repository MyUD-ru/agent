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
	"time"

	"github.com/MyUD-ru/agent/internal/protocol"
)

const (
	defaultDialTimeout   = 10 * time.Second
	streamHeaderTimeout  = 10 * time.Second
	maxStreamHeaderBytes = 16 << 10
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
	targetID, reader, err := h.readOpen(stream)
	if err != nil {
		h.logger.Warn("invalid data stream", "error", err)
		_ = stream.Close()
		return
	}
	target, ok := h.registry.Lookup(targetID)
	if !ok {
		h.logger.Warn("unknown target", "target_id", targetID)
		_ = stream.Close()
		return
	}
	dialer := net.Dialer{Timeout: h.dialTimeout, KeepAlive: 30 * time.Second}
	targetConn, err := dialer.DialContext(ctx, "tcp", target.Address)
	if err != nil {
		h.logger.Warn("dial target failed", "target_id", target.ID, "error", err)
		_ = stream.Close()
		return
	}
	defer func() {
		_ = targetConn.Close()
		_ = stream.Close()
	}()
	h.proxy(ctx, stream, targetConn, reader)
}

func (h *Handler) readOpen(stream net.Conn) (string, *bufio.Reader, error) {
	if err := stream.SetReadDeadline(time.Now().Add(streamHeaderTimeout)); err != nil {
		return "", nil, fmt.Errorf("set header deadline: %w", err)
	}
	reader := bufio.NewReaderSize(stream, 4<<10)
	line, err := readLineLimited(reader, maxStreamHeaderBytes)
	if err != nil {
		return "", nil, fmt.Errorf("read open header: %w", err)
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

func (h *Handler) proxy(ctx context.Context, stream net.Conn, target net.Conn, fromStream io.Reader) {
	stop := context.AfterFunc(ctx, func() {
		_ = stream.Close()
		_ = target.Close()
	})
	defer stop()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, err := io.Copy(target, fromStream)
		if err != nil {
			_ = target.Close()
			_ = stream.Close()
			return
		}
		closeWrite(target)
	}()
	go func() {
		defer wg.Done()
		_, err := io.Copy(stream, target)
		if err != nil {
			_ = stream.Close()
			_ = target.Close()
			return
		}
		// yamux Stream.Close is a graceful write-side close; the other
		// goroutine may still be reading from the stream.
		_ = stream.Close()
	}()
	wg.Wait()
}

func closeWrite(conn net.Conn) {
	if writer, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = writer.CloseWrite()
	}
}
