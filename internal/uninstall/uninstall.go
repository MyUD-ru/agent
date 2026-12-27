package uninstall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	DefaultBinaryPath = "/usr/bin/myud"
	DefaultStateDir   = "/var/lib/myud"
	DefaultUnitDir    = "/etc/systemd/system"
)

var unitFiles = []string{
	"myud-update.timer",
	"myud-update.service",
	"myud.service",
}

var wantsLinks = []string{
	filepath.Join("timers.target.wants", "myud-update.timer"),
	filepath.Join("multi-user.target.wants", "myud-update.service"),
	filepath.Join("multi-user.target.wants", "myud.service"),
}

// Options controls the files and systemd actions removed by Remove.
type Options struct {
	BinaryPath string
	StateDir   string
	UnitDir    string
	Run        func(context.Context, ...string) error
}

// Remove stops agent services, disables the update timer and removes the
// binary, unit files, generated symlinks, pairing state and local settings.
func Remove(ctx context.Context, options Options) error {
	if options.BinaryPath == "" {
		options.BinaryPath = DefaultBinaryPath
	}
	if options.StateDir == "" {
		options.StateDir = DefaultStateDir
	}
	if options.UnitDir == "" {
		options.UnitDir = DefaultUnitDir
	}
	if options.StateDir == string(filepath.Separator) {
		return errors.New("некорректный каталог настроек")
	}
	if options.Run == nil {
		options.Run = runSystemctl
	}

	if err := options.Run(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("перечитать systemd: %w", err)
	}
	if unitExists(options.UnitDir, "myud-update.timer") {
		if err := options.Run(ctx, "disable", "--now", "myud-update.timer"); err != nil {
			return fmt.Errorf("остановить таймер автообновления: %w", err)
		}
	}
	if unitExists(options.UnitDir, "myud-update.service") {
		if err := options.Run(ctx, "stop", "myud-update.service"); err != nil {
			return fmt.Errorf("остановить службу автообновления: %w", err)
		}
	}
	if unitExists(options.UnitDir, "myud.service") {
		if err := options.Run(ctx, "disable", "--now", "myud.service"); err != nil {
			return fmt.Errorf("остановить службу агента: %w", err)
		}
	}

	for _, name := range unitFiles {
		if err := removeFile(filepath.Join(options.UnitDir, name)); err != nil {
			return fmt.Errorf("удалить unit %s: %w", name, err)
		}
	}
	for _, name := range wantsLinks {
		if err := removeFile(filepath.Join(options.UnitDir, name)); err != nil {
			return fmt.Errorf("удалить ссылку %s: %w", name, err)
		}
	}
	if err := removeFile(options.BinaryPath); err != nil {
		return fmt.Errorf("удалить программу %s: %w", options.BinaryPath, err)
	}
	if err := os.RemoveAll(options.StateDir); err != nil {
		return fmt.Errorf("удалить настройки %s: %w", options.StateDir, err)
	}
	if err := options.Run(ctx, "daemon-reload"); err != nil {
		return fmt.Errorf("перечитать systemd после удаления: %w", err)
	}
	return nil
}

func unitExists(directory, name string) bool {
	_, err := os.Lstat(filepath.Join(directory, name))
	return err == nil
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func runSystemctl(ctx context.Context, args ...string) error {
	command := exec.CommandContext(ctx, "systemctl", args...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("systemctl %s: %s", strings.Join(args, " "), detail)
	}
	return nil
}
