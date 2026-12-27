package main

import (
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestNotifySystemdReportsConnectionState(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "notify.sock")
	listener, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: socket, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	t.Setenv("NOTIFY_SOCKET", socket)

	for _, step := range []struct {
		connected bool
		status    string
	}{
		{false, "STATUS=Waiting for MyUD"},
		{true, "STATUS=Connected to MyUD"},
		{false, "STATUS=Waiting for MyUD"},
	} {
		notifySystemd(step.connected)
		if err := listener.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		var payload [128]byte
		n, err := listener.Read(payload[:])
		if err != nil {
			t.Fatal(err)
		}
		if got := string(payload[:n]); got != step.status {
			t.Fatalf("status = %q, want %q", got, step.status)
		}
	}
}
