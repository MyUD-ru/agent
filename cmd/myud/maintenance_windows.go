package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/MyUD-ru/agent/internal/update"
	"golang.org/x/sys/windows"
)

func updateWindows(ctx context.Context, updater *update.Updater) (update.Result, error) {
	unlock, err := lockWindowsMaintenance()
	if err != nil {
		return update.Result{}, err
	}
	defer unlock()
	executable, err := windowsCLIPath()
	if err != nil {
		return update.Result{}, err
	}
	return updater.UpdateWindows(ctx, filepath.Dir(executable))
}

func lockWindowsMaintenance() (func(), error) {
	unlock, err := update.LockDesktop()
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, errors.New("сначала выберите «Выйти» в меню значка MyUD Agent")
	}
	return unlock, err
}

func windowsCLIPath() (string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(filepath.Base(executable), "myud.exe") {
		return "", errors.New("запустите команду из файла myud.exe")
	}
	return executable, nil
}

func prepareWindowsUninstall(configPath string) (func(), error) {
	local := os.Getenv("LOCALAPPDATA")
	if local == "" || !strings.EqualFold(filepath.Clean(configPath), filepath.Join(local, "myud", "agent.json")) {
		return nil, errors.New("для удаления запустите команду с обычным путём к настройкам Windows")
	}
	if _, err := windowsCLIPath(); err != nil {
		return nil, err
	}
	return lockWindowsMaintenance()
}

func removeWindowsInstallation(configPath string) error {
	executable, err := windowsCLIPath()
	if err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	directory := filepath.Dir(executable)
	for _, file := range []string{
		filepath.Join(directory, "myud-tray.exe"),
		filepath.Join(directory, "myud-tray.exe.old"),
		filepath.Join(directory, "myud.exe.old"),
		configPath,
	} {
		if err := removeWindowsFile(file); err != nil {
			return err
		}
	}
	// Delete the configuration directory only if it is now empty.
	_ = os.Remove(filepath.Dir(configPath))

	placeholder, err := os.CreateTemp(directory, ".myud-uninstall-*.exe")
	if err != nil {
		return err
	}
	renamed := placeholder.Name()
	if err := placeholder.Close(); err != nil {
		_ = os.Remove(renamed)
		return err
	}
	if err := os.Rename(executable, renamed); err != nil {
		_ = os.Remove(renamed)
		return err
	}
	// Windows keeps the active image locked until this process exits.
	// Use a fixed cleanup command and pass the exact file via the environment.
	const removeAfterExit = `
		$parent = Get-Process -Id ([int]$env:MYUD_REMOVE_PID) -ErrorAction SilentlyContinue
		if ($parent) { $null = $parent.WaitForExit(30000) }
		Remove-Item -LiteralPath $env:MYUD_REMOVE_FILE -ErrorAction Stop
	`
	command := exec.Command(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", removeAfterExit)
	command.Env = append(os.Environ(), "MYUD_REMOVE_PID="+strconv.Itoa(os.Getpid()), "MYUD_REMOVE_FILE="+renamed)
	command.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := command.Start(); err != nil {
		return errors.Join(err, os.Rename(renamed, executable))
	}
	return command.Process.Release()
}

func removeWindowsFile(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("не удалось удалить файл %s: это не обычный файл", filepath.Base(path))
	}
	return os.Remove(path)
}
