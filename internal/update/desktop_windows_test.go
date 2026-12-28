package update

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func windowsBundle(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for filename, content := range files {
		entry, err := writer.Create(filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestWindowsUpdateReplacesBothExecutables(t *testing.T) {
	dir := t.TempDir()
	for _, name := range windowsExecutables {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	incomplete := windowsBundle(t, map[string]string{"myud.exe": "incomplete update"})
	if err := installWindowsBundle(context.Background(), dir, incomplete); err == nil {
		t.Fatal("installed an incomplete Windows bundle")
	}
	for _, name := range windowsExecutables {
		assertWindowsFile(t, filepath.Join(dir, name), "old "+name)
	}

	complete := windowsBundle(t, map[string]string{
		"myud.exe": "new CLI", "myud-tray.exe": "new tray", "../other.exe": "ignore",
	})
	if err := installWindowsBundle(context.Background(), dir, complete); err != nil {
		t.Fatal(err)
	}
	assertWindowsFile(t, filepath.Join(dir, "myud.exe"), "new CLI")
	assertWindowsFile(t, filepath.Join(dir, "myud-tray.exe"), "new tray")
	assertWindowsFile(t, filepath.Join(dir, "myud-tray.exe.old"), "old myud-tray.exe")
	ClearWindowsBackups(dir)
	if _, err := os.Stat(filepath.Join(dir, "myud-tray.exe.old")); !os.IsNotExist(err) {
		t.Fatalf("backup still exists: %v", err)
	}
}

func assertWindowsFile(t *testing.T, path, expected string) {
	t.Helper()
	if data, err := os.ReadFile(path); err != nil || string(data) != expected {
		t.Fatalf("%s = %q, %v; want %q", path, data, err, expected)
	}
}
