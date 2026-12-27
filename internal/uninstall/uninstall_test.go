package uninstall

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func createFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestRemoveStopsServicesAndRemovesFiles(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	options := Options{
		BinaryPath: filepath.Join(root, "bin", "myud"),
		StateDir:   filepath.Join(root, "state"),
		UnitDir:    filepath.Join(root, "systemd"),
	}
	createFile(t, options.BinaryPath, "binary")
	createFile(t, filepath.Join(options.StateDir, "agent.json"), "{}")
	createFile(t, filepath.Join(options.StateDir, "nested", "setting"), "x")
	for _, name := range unitFiles {
		createFile(t, filepath.Join(options.UnitDir, name), name)
	}
	for _, name := range wantsLinks {
		createFile(t, filepath.Join(options.UnitDir, name), "wants")
	}

	var calls [][]string
	options.Run = func(_ context.Context, args ...string) error {
		calls = append(calls, append([]string(nil), args...))
		return nil
	}

	if err := Remove(context.Background(), options); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	wantCalls := [][]string{
		{"daemon-reload"},
		{"disable", "--now", "myud-update.timer"},
		{"stop", "myud-update.service"},
		{"disable", "--now", "myud.service"},
		{"daemon-reload"},
	}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", calls, wantCalls)
	}
	for _, path := range []string{options.BinaryPath, options.StateDir} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", path, err)
		}
	}
	for _, name := range append(append([]string(nil), unitFiles...), wantsLinks...) {
		if _, err := os.Stat(filepath.Join(options.UnitDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s still exists: %v", name, err)
		}
	}
}

func TestRemoveWorksWithoutInstalledUnits(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	options := Options{
		BinaryPath: filepath.Join(root, "bin", "myud"),
		StateDir:   filepath.Join(root, "state"),
		UnitDir:    filepath.Join(root, "systemd"),
	}
	createFile(t, options.BinaryPath, "binary")
	createFile(t, filepath.Join(options.StateDir, "agent.json"), "{}")
	var calls [][]string
	options.Run = func(_ context.Context, args ...string) error {
		calls = append(calls, args)
		return nil
	}

	if err := Remove(context.Background(), options); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if len(calls) != 2 || !reflect.DeepEqual(calls[0], []string{"daemon-reload"}) || !reflect.DeepEqual(calls[1], []string{"daemon-reload"}) {
		t.Fatalf("calls = %v", calls)
	}
}

func TestRemoveAbortsBeforeDeletingOnSystemdFailure(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	options := Options{
		BinaryPath: filepath.Join(root, "bin", "myud"),
		StateDir:   filepath.Join(root, "state"),
		UnitDir:    filepath.Join(root, "systemd"),
		Run: func(context.Context, ...string) error {
			return errors.New("systemd unavailable")
		},
	}
	createFile(t, options.BinaryPath, "binary")

	err := Remove(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "systemd unavailable") {
		t.Fatalf("Remove error = %v", err)
	}
	if _, statErr := os.Stat(options.BinaryPath); statErr != nil {
		t.Fatalf("binary was deleted despite failure: %v", statErr)
	}
}

func TestRemoveRejectsRootStateDirectory(t *testing.T) {
	t.Parallel()
	options := Options{StateDir: string(filepath.Separator)}
	options.Run = func(context.Context, ...string) error {
		t.Fatal("systemctl should not be called")
		return nil
	}
	if err := Remove(context.Background(), options); err == nil {
		t.Fatal("Remove accepted an empty root state directory")
	}
}
