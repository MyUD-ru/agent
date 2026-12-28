//go:build !windows

package main

import (
	"context"
	"errors"

	"github.com/MyUD-ru/agent/internal/update"
)

var errWindowsOnly = errors.New("команда доступна в Windows")

func updateWindows(context.Context, *update.Updater) (update.Result, error) {
	return update.Result{}, errWindowsOnly
}

func prepareWindowsUninstall(string) (func(), error) {
	return nil, errWindowsOnly
}

func removeWindowsInstallation(string) error {
	return errWindowsOnly
}
