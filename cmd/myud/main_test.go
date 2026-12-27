package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MyUD-ru/agent/internal/state"
)

func TestVersion(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("version exit code = %d, want %d", code, exitOK)
	}
	if got := stdout.String(); got != "myud dev\n" {
		t.Fatalf("version output = %q", got)
	}
}

func TestRunWithoutLinkDoesNotConnect(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "--config", path}, &stdout, &stderr)
	if code != exitConfig {
		t.Fatalf("run exit code = %d, want %d; stderr: %s", code, exitConfig, stderr.String())
	}
	if !strings.Contains(stderr.String(), "not linked") {
		t.Fatalf("run stderr = %q, want not linked message", stderr.String())
	}
}

func TestStatusDoesNotPrintToken(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	const secret = "must-not-appear"
	if err := state.Save(path, &state.State{
		Server:   "https://myud.ru",
		AgentID:  "agent-1",
		Token:    secret,
		WSURL:    "wss://connect.myud.ru/agent/ws",
		Name:     "home-server",
		PairedAt: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"status", "--config", path}, &stdout, &stderr); code != exitOK {
		t.Fatalf("status exit code = %d; stderr: %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("status output leaked the token: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "agent-1") {
		t.Fatalf("status output = %q, want agent id", stdout.String())
	}
}
