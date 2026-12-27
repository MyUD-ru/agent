package main

import (
	"net"
	"os"
	"time"
)

func notifySystemd(connected bool) {
	socket := os.Getenv("NOTIFY_SOCKET")
	if socket == "" {
		return
	}
	status := "Waiting for MyUD"
	if connected {
		status = "Connected to MyUD"
	}
	conn, err := net.DialTimeout("unixgram", socket, time.Second)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write([]byte("STATUS=" + status))
}
