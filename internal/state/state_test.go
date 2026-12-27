package state

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "nested", "agent.json")
	want := &State{
		Server:   "https://myud.ru",
		AgentID:  "agent-1",
		Token:    "test-token",
		WSURL:    "wss://connect.myud.ru/agent/ws",
		Name:     "home-server",
		PairedAt: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
	}
	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if *got != *want {
		t.Fatalf("Load = %+v, want %+v", *got, *want)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if gotMode := info.Mode().Perm(); gotMode != 0o600 {
			t.Fatalf("state mode = %o, want 600", gotMode)
		}
	}
}

func TestLoadNotLinked(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	_, err := Load(path)
	if !errors.Is(err, ErrNotLinked) {
		t.Fatalf("Load error = %v, want ErrNotLinked", err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load error = %v, want fs.ErrNotExist", err)
	}
}

func TestLoadMalformed(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load malformed state returned nil error")
	}
}

func TestLoadRejectsOversizedState(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	data := append([]byte("{}"), bytes.Repeat([]byte(" "), maxStateBytes)...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load accepted an oversized state file")
	}
}

func TestLoadRejectsLoosePermissions(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose Unix permission bits")
	}
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(`{"token":"test"}`), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load with 0644 state returned nil error")
	}
}

func TestSaveOverwrites(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := Save(path, &State{Token: "first"}); err != nil {
		t.Fatalf("Save first: %v", err)
	}
	if err := Save(path, &State{Token: "second"}); err != nil {
		t.Fatalf("Save second: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.Token != "second" {
		t.Fatalf("token = %q, want %q", got.Token, "second")
	}
}

func TestDefaultPathHonorsEnvironment(t *testing.T) {
	want := filepath.Join(t.TempDir(), "custom.json")
	t.Setenv("MYUD_CONFIG", want)
	got, err := DefaultPath()
	if err != nil {
		t.Fatalf("DefaultPath: %v", err)
	}
	if got != want {
		t.Fatalf("DefaultPath = %q, want %q", got, want)
	}
}
