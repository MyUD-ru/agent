package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os/signal"
	"runtime"
	"time"

	"github.com/MyUD-ru/agent/internal/buildinfo"
	"github.com/MyUD-ru/agent/internal/update"
)

func runUpdate(args []string, stdout, stderr io.Writer) int {
	out := newPrinter(stdout)
	errOut := newPrinter(stderr)

	var (
		check   bool
		quiet   bool
		verbose bool
	)
	flags := flag.NewFlagSet("myud update", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	flags.BoolVar(&check, "check", false, "только проверить обновление")
	flags.BoolVar(&quiet, "quiet", false, "не выводить сообщение, если обновлений нет")
	flags.BoolVar(&verbose, "verbose", false, "показать технические подробности")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			updateUsage(stdout)
			return exitOK
		}
		return commandUsageFailure(errOut, "Не удалось разобрать параметры команды", "update")
	}
	if flags.NArg() != 0 {
		return commandUsageFailure(errOut, "Команда не принимает лишних аргументов", "update")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		errOut.failureBlock("Обновление доступно на Linux и Windows", nil, false)
		return exitError
	}
	if buildinfo.Version == "dev" {
		errOut.failureBlock("Это локальная сборка MyUD Agent", nil, false,
			"Обновление доступно только для установленного релиза.",
		)
		return exitError
	}
	if runtime.GOOS == "linux" && !check && !isRoot() {
		errOut.failureBlock("Для обновления нужны права администратора", nil, false,
			"Запустите команду так:",
			"  "+errOut.command("sudo myud update"),
		)
		return exitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()

	updater := update.New(buildinfo.Version)
	updater.Client = &http.Client{Timeout: 2 * time.Minute}

	if check {
		result, err := updater.Check(ctx)
		if err != nil {
			reportUpdateFailure(errOut, "Не удалось проверить обновления", err, verbose)
			return exitError
		}
		if result.UpdateAvailable {
			out.title("Доступно обновление MyUD Agent")
			fmt.Fprintf(out.w, "  Установлена версия %s, доступна %s.\n\n", result.CurrentVersion, result.LatestVersion)
			if !quiet {
				fmt.Fprintln(out.w, "  Установите обновление командой:")
				if runtime.GOOS == "windows" {
					fmt.Fprintln(out.w, "    Выберите «Проверить обновления» в трее или выполните .\\myud.exe update после выхода из трея.")
				} else {
					fmt.Fprintln(out.w, "    "+out.command("sudo myud update"))
				}
			}
		} else if !quiet {
			out.successBlock("Обновлений нет", "Установлена последняя версия MyUD Agent: "+result.CurrentVersion)
		}
		return exitOK
	}

	var result update.Result
	var err error
	if runtime.GOOS == "windows" {
		result, err = updateWindows(ctx, updater)
	} else {
		result, err = updater.Update(ctx)
	}
	if err != nil {
		reportUpdateFailure(errOut, "Не удалось обновить MyUD Agent", err, verbose)
		return exitError
	}
	if result.Updated {
		if runtime.GOOS == "windows" {
			out.successBlock("MyUD Agent обновлён", "Новая версия: "+out.bold(result.LatestVersion), "Откройте myud-tray.exe.")
			return exitOK
		}
		out.successBlock("MyUD Agent обновлён",
			"Новая версия: "+out.bold(result.LatestVersion),
			"Служба перезапущена. Проверка обновлений теперь работает автоматически.",
		)
	} else if !quiet {
		out.successBlock("Установлена последняя версия MyUD Agent", "Версия: "+result.CurrentVersion)
	}
	return exitOK
}

func reportUpdateFailure(out printer, title string, err error, verbose bool) {
	if isNetworkError(err) {
		out.failureBlock("Нет связи с GitHub", err, verbose,
			"Проверьте подключение к интернету и повторите попытку.",
		)
		return
	}
	out.failureBlock(title, err, verbose,
		"Повторите попытку позже.",
		"Если ошибка повторится, запустите команду с параметром --verbose.",
	)
}
