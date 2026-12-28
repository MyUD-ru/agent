// Package state stores the small local identity of a linked agent: pairing
// token, hub WebSocket URL and display metadata. Target configuration is never
// persisted here; it is received from the hub over the authenticated control
// stream.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrNotLinked means no local pairing state exists yet.
var ErrNotLinked = errors.New("agent is not linked")

const maxStateBytes = 256 << 10

// State is the persisted pairing result. It may be read only by the agent's
// system user.
type State struct {
	Server   string    `json:"server"`
	AgentID  string    `json:"agent_id"`
	Token    string    `json:"token"`
	WSURL    string    `json:"ws_url"`
	Name     string    `json:"name"`
	PairedAt time.Time `json:"paired_at"`
}

// DefaultPath returns the state path. MYUD_CONFIG overrides it. Linux uses a
// system path for the service, Windows uses the current user's local profile.
func DefaultPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("MYUD_CONFIG")); p != "" {
		return p, nil
	}
	switch runtime.GOOS {
	case "linux":
		return "/var/lib/myud/agent.json", nil
	case "windows":
		localAppData := os.Getenv("LOCALAPPDATA")
		if localAppData == "" {
			return "", fmt.Errorf("LOCALAPPDATA is not set; pass --config")
		}
		return filepath.Join(localAppData, "myud", "agent.json"), nil
	default:
		dir, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, "myud", "agent.json"), nil
	}
}

// Load reads pairing state. On Unix it refuses files readable or writable by
// group/others.
func Load(path string) (*State, error) {
	if path == "" {
		return nil, fmt.Errorf("state path is empty")
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotLinked, err)
		}
		return nil, fmt.Errorf("stat state %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state path %s is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotLinked, err)
		}
		return nil, fmt.Errorf("open state %s: %w", path, err)
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat open state %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("state path %s is not a regular file", path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("state file %s is accessible to other users; run chmod 600", path)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxStateBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read state %s: %w", path, err)
	}
	if len(data) > maxStateBytes {
		return nil, fmt.Errorf("state file %s exceeds %d bytes", path, maxStateBytes)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parse state %s: %w", path, err)
	}
	return &st, nil
}

// Save writes pairing state atomically with 0600 permissions.
func Save(path string, st *State) error {
	if path == "" {
		return fmt.Errorf("state path is empty")
	}
	if st == nil {
		return fmt.Errorf("state is nil")
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	data = append(data, '\n')
	if len(data) > maxStateBytes {
		return fmt.Errorf("state exceeds %d bytes", maxStateBytes)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".agent-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary state: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set state permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write state: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync state: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close state: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace state %s: %w", path, err)
	}
	return nil
}
