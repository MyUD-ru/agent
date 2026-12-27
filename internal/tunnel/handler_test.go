package tunnel

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestProxyReleasesIdleConnections(t *testing.T) {
	t.Parallel()
	stream, hub := net.Pipe()
	defer stream.Close()
	defer hub.Close()
	target, service := net.Pipe()
	defer service.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy(context.Background(), stream, target, stream, 20*time.Millisecond, time.Second)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy did not unblock idle readers")
	}
	_ = service.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := service.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("read from released target returned %v, want EOF", err)
	}
}
