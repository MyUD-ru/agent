package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/MyUD-ru/agent/internal/buildinfo"
	"github.com/MyUD-ru/agent/internal/pairing"
	"github.com/MyUD-ru/agent/internal/state"
	"github.com/MyUD-ru/agent/internal/uninstall"
)

func runUninstall(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	out := newPrinter(stdout)
	errOut := newPrinter(stderr)

	var verbose bool
	flags := flag.NewFlagSet("myud uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Usage = func() {}
	flags.BoolVar(&verbose, "verbose", false, "показать технические подробности")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			uninstallUsage(stdout)
			return exitOK
		}
		return commandUsageFailure(errOut, "Не удалось разобрать параметры команды", "uninstall")
	}
	if flags.NArg() != 0 {
		return commandUsageFailure(errOut, "Команда не принимает лишних аргументов", "uninstall")
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		errOut.failureBlock("Удаление доступно на Linux и Windows", nil, false)
		return exitError
	}
	if runtime.GOOS == "linux" && !isRoot() {
		errOut.failureBlock("Для удаления нужны права администратора", nil, false,
			"Запустите команду так:",
			"  "+errOut.command("sudo myud uninstall"),
		)
		return exitError
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	if !requireInteractiveTerminal(stdin) {
		errOut.failureBlock("Для удаления нужен интерактивный терминал", nil, false,
			"Запустите команду в SSH или обычном терминале, а не через конвейер.",
		)
		return exitError
	}

	configPath, err := state.DefaultPath()
	if err != nil {
		errOut.failureBlock("Не удалось определить файл привязки", err, verbose)
		return exitError
	}
	if runtime.GOOS == "windows" {
		unlock, err := prepareWindowsUninstall(configPath)
		if err != nil {
			errOut.failureBlock(err.Error(), nil, verbose)
			return exitError
		}
		defer unlock()
	}
	linkNote := ""
	st, err := state.Load(configPath)
	if err != nil {
		if !errors.Is(err, state.ErrNotLinked) {
			errOut.failureBlock("Не удалось прочитать данные привязки", err, verbose,
				"Проверьте файл привязки или повторите команду после восстановления доступа.",
			)
			return exitError
		}
		linkNote = "Файл привязки не найден; локальная привязка отсутствует."
	} else {
		server := stateServerURL(st.Server, st.WSURL)
		if server == "" || strings.TrimSpace(st.Token) == "" {
			errOut.failureBlock("Данные привязки неполные", nil, false,
				"Проверьте, что агент отвязан в разделе «Агенты» на myud.ru, и повторите команду.",
			)
			return exitError
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		client, clientErr := pairing.New(server, nil, "myud/"+buildinfo.Version)
		if clientErr != nil {
			cancel()
			errOut.failureBlock("Не удалось проверить привязку", clientErr, verbose)
			return exitError
		}
		linked, statusErr := client.Status(ctx, st.Token)
		cancel()
		if statusErr != nil {
			errOut.failureBlock("Не удалось проверить привязку", statusErr, verbose,
				"Проверьте подключение к интернету и повторите команду.",
			)
			return exitError
		}
		if linked {
			retry := "sudo myud uninstall"
			if runtime.GOOS == "windows" {
				retry = ".\\myud.exe uninstall"
			}
			errOut.failureBlock("Агент ещё привязан к MyUD", nil, false,
				"Сначала отвяжите его в разделе «Агенты» на myud.ru.",
				"После отвязки запустите удаление снова:",
				"  "+errOut.command(retry),
			)
			return exitError
		}
		linkNote = "Агент отвязан от MyUD."
	}

	out.title("Удаление MyUD Agent")
	fmt.Fprintln(out.w)
	fmt.Fprintln(out.w, "  Будут удалены:")
	if runtime.GOOS == "windows" {
		fmt.Fprintln(out.w, "    • myud.exe, myud-tray.exe и их резервные копии")
		fmt.Fprintln(out.w, "    • данные привязки в папке MyUD текущего пользователя")
	} else {
		fmt.Fprintln(out.w, "    • служба myud.service и её автозапуск")
		fmt.Fprintln(out.w, "    • таймер и служба автообновления")
		fmt.Fprintln(out.w, "    • программа /usr/bin/myud")
		fmt.Fprintln(out.w, "    • файл привязки и все настройки в /var/lib/myud")
		fmt.Fprintln(out.w, "    • unit-файлы в /etc/systemd/system")
	}
	fmt.Fprintln(out.w)
	fmt.Fprintln(out.w, "  Агент перестанет работать. Все локальные настройки, привязка и")
	fmt.Fprintln(out.w, "  реквизиты будут потеряны; восстановить их не получится.")
	fmt.Fprintln(out.w, "  Если агент ещё виден в разделе «Агенты» кабинета, отвяжите его заранее.")
	fmt.Fprintln(out.w)
	if linkNote != "" {
		fmt.Fprintln(out.w, "  "+linkNote)
		fmt.Fprintln(out.w)
	}

	scanner := bufio.NewScanner(stdin)
	if !askConfirmation(scanner, out, "Введите «да» (без кавычек) и нажмите Enter: ", "да") {
		out.warningBlock("Удаление отменено", "Ничего не изменено.")
		return exitCanceled
	}

	out.warningBlock("Последнее предупреждение",
		"Программа, файл привязки и настройки будут удалены безвозвратно.",
		"Восстановить их будет нельзя.",
	)
	if !askConfirmation(scanner, out, "Введите «удалить всё» (без кавычек) и нажмите Enter: ", "удалить всё") {
		out.warningBlock("Удаление отменено", "Ничего не изменено.")
		return exitCanceled
	}

	fmt.Fprintln(out.w, "\nУдаляем MyUD Agent…")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if runtime.GOOS == "windows" {
		if err := removeWindowsInstallation(configPath); err != nil {
			errOut.failureBlock("Не удалось полностью удалить MyUD Agent", err, verbose)
			return exitError
		}
		out.successBlock("MyUD Agent удалён", "Файл команды будет удалён после завершения этого процесса.")
		return exitOK
	}
	if err := uninstall.Remove(ctx, uninstall.Options{}); err != nil {
		errOut.failureBlock("Не удалось полностью удалить MyUD Agent", err, verbose,
			"Проверьте оставшиеся службы и файлы и повторите попытку.",
		)
		return exitError
	}
	out.successBlock("MyUD Agent удалён",
		"Службы, таймер, программа, привязка и настройки удалены.",
		"Если агент всё ещё виден в разделе «Агенты» кабинета, отвяжите его там.",
	)
	return exitOK
}

func askConfirmation(scanner *bufio.Scanner, out printer, prompt, expected string) bool {
	fmt.Fprint(out.w, "  "+prompt)
	if !scanner.Scan() {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(scanner.Text()), expected)
}

func requireInteractiveTerminal(stdin io.Reader) bool {
	file, ok := stdin.(*os.File)
	if !ok {
		return true
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func stateServerURL(server, wsURL string) string {
	if value := strings.TrimSpace(server); value != "" {
		return value
	}
	parsed, err := url.Parse(strings.TrimSpace(wsURL))
	if err != nil || parsed.Host == "" {
		return ""
	}
	scheme := "https"
	if parsed.Scheme == "ws" {
		scheme = "http"
	}
	return scheme + "://" + parsed.Host
}
