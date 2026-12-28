package update

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

var windowsExecutables = [...]string{"myud.exe", "myud-tray.exe"}

// LockDesktop excludes a second tray or a console maintenance operation.
func LockDesktop() (func(), error) {
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Local\MyUD.Agent.Tray`))
	if err != nil {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return nil, err
	}
	return func() { _ = windows.CloseHandle(handle) }, nil
}

func ClearWindowsBackups(directory string) {
	for _, name := range windowsExecutables {
		_ = os.Remove(filepath.Join(directory, name+".old"))
	}
}

func (u *Updater) UpdateWindows(ctx context.Context, directory string) (Result, error) {
	result, err := u.Check(ctx)
	if err != nil || !result.UpdateAvailable {
		return result, err
	}
	if u.Arch != "amd64" && u.Arch != "arm64" {
		return result, fmt.Errorf("неподдерживаемая архитектура %q", u.Arch)
	}
	bundle, err := u.downloadVerifiedBundle(ctx, result.LatestVersion, "myud-windows-"+u.Arch+".zip")
	if err != nil {
		return result, err
	}
	if err := installWindowsBundle(ctx, directory, bundle); err != nil {
		return result, err
	}
	result.Updated = true
	return result, nil
}

func installWindowsBundle(ctx context.Context, directory string, data []byte) error {
	bundle, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("открыть ZIP обновления: %w", err)
	}
	stage, err := os.MkdirTemp(directory, ".myud-update-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stage) }()

	for _, entry := range bundle.File {
		if entry.Name != windowsExecutables[0] && entry.Name != windowsExecutables[1] {
			continue
		}
		if !entry.Mode().IsRegular() || entry.UncompressedSize64 > maxExtractedFileBytes {
			return fmt.Errorf("неподходящий файл в архиве: %s", entry.Name)
		}
		if err := stageWindowsExecutable(stage, entry); err != nil {
			return err
		}
	}
	for _, name := range windowsExecutables {
		if _, err := os.Stat(filepath.Join(stage, name)); err != nil {
			return fmt.Errorf("в архиве нет %s: %w", name, err)
		}
		target := filepath.Join(directory, name)
		info, err := os.Lstat(target)
		if err != nil {
			return fmt.Errorf("проверить %s: %w", name, err)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s не является обычным файлом", name)
		}
		if err := os.Remove(target + ".old"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("удалить резервную копию %s: %w", name, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	var moved []string
	restore := func(cause error) error {
		for i := len(moved) - 1; i >= 0; i-- {
			target := moved[i]
			cause = errors.Join(cause, os.Rename(target+".old", target))
		}
		return cause
	}
	for _, name := range windowsExecutables {
		target := filepath.Join(directory, name)
		// Windows allows renaming a running executable, then placing the new
		// file under the original name. Its old image remains locked until exit.
		if err := os.Rename(target, target+".old"); err != nil {
			return restore(err)
		}
		moved = append(moved, target)
		if err := os.Rename(filepath.Join(stage, name), target); err != nil {
			return restore(err)
		}
	}
	return nil
}

func stageWindowsExecutable(directory string, entry *zip.File) error {
	source, err := entry.Open()
	if err != nil {
		return err
	}
	defer source.Close()
	destination, err := os.OpenFile(filepath.Join(directory, entry.Name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	count, writeErr := io.Copy(destination, io.LimitReader(source, maxExtractedFileBytes+1))
	if err := errors.Join(writeErr, destination.Sync(), destination.Close()); err != nil {
		return err
	}
	if count != int64(entry.UncompressedSize64) || count == 0 || count > maxExtractedFileBytes {
		return fmt.Errorf("неверный размер %s", entry.Name)
	}
	return nil
}
