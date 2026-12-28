package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsCleanupRemovesOnlyAgentFiles(t *testing.T) {
	const childConfig = "MYUD_TEST_UNINSTALL_CONFIG"
	if config := os.Getenv(childConfig); config != "" {
		if err := removeWindowsInstallation(config); err != nil {
			t.Fatal(err)
		}
		return
	}

	root := t.TempDir()
	stateDir := filepath.Join(root, "profile", "myud")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(stateDir, "agent.json")
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(testBinary)
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "myud.exe")
	if err := os.WriteFile(child, image, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{config, filepath.Join(root, "myud-tray.exe"), filepath.Join(root, "other.txt")} {
		if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	command := exec.Command(child, "-test.run=^TestWindowsCleanupRemovesOnlyAgentFiles$")
	command.Env = append(os.Environ(), childConfig+"="+config)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("Windows cleanup failed: %v\n%s", err, output)
	}
	for _, file := range []string{child, config, filepath.Join(root, "myud-tray.exe")} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("agent file still exists: %s (%v)", file, err)
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		files, err := filepath.Glob(filepath.Join(root, ".myud-uninstall-*.exe"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Windows cleanup left the old executable")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if data, err := os.ReadFile(filepath.Join(root, "other.txt")); err != nil || string(data) != "fixture" {
		t.Fatalf("unrelated file was changed: %q, %v", data, err)
	}
}
