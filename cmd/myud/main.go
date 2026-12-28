package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/MyUD-ru/agent/internal/agent"
	"github.com/MyUD-ru/agent/internal/buildinfo"
	"github.com/MyUD-ru/agent/internal/pairing"
	"github.com/MyUD-ru/agent/internal/state"
)

const (
	defaultServer = "https://myud.ru"

	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitConfig   = 78
	exitCanceled = 130
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage(stdout)
		return exitOK
	case "version", "--version":
		if len(args) > 1 {
			errOut := newPrinter(stderr)
			errOut.failureBlock("Команда version не принимает параметров", nil, false,
				"Запустите её так:",
				"  "+errOut.command("myud version"),
			)
			return exitUsage
		}
		out := newPrinter(stdout)
		fmt.Fprintf(stdout, "%s %s\n", out.bold("MyUD Agent"), out.dim("· версия "+buildinfo.Version))
		return exitOK
	case "login":
		return runLogin(args[1:], stdout, stderr)
	case "run":
		return runAgent(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "update":
		return runUpdate(args[1:], stdout, stderr)
	case "uninstall":
		return runUninstall(args[1:], os.Stdin, stdout, stderr)
	default:
		errOut := newPrinter(stderr)
		errOut.failureBlock(fmt.Sprintf("Неизвестная команда «%s»", args[0]), nil, false,
			"Список команд:",
			"  "+errOut.command("myud help"),
		)
		usage(stderr)
		return exitUsage
	}
}

func runLogin(args []string, stdout, stderr io.Writer) int {
	out := newPrinter(stdout)
	errOut := newPrinter(stderr)
	serverURL := defaultServer
	if envServer := strings.TrimSpace(os.Getenv("MYUD_SERVER")); envServer != "" {
		serverURL = envServer
	}
	name := defaultName()
	var (
		configPath string
		verbose    bool
	)
	fs := flag.NewFlagSet("myud login", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.StringVar(&serverURL, "server", serverURL, "адрес сервера MyUD")
	fs.StringVar(&name, "name", name, "название машины в разделе «Агенты»")
	fs.StringVar(&configPath, "config", "", "файл с данными привязки")
	fs.BoolVar(&verbose, "verbose", false, "показать технические подробности")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			loginUsage(stdout)
			return exitOK
		}
		return commandUsageFailure(errOut, "Не удалось разобрать параметры команды", "login")
	}
	if fs.NArg() != 0 {
		return commandUsageFailure(errOut, "Команда не принимает лишних аргументов", "login")
	}
	if configPath == "" {
		var err error
		configPath, err = state.DefaultPath()
		if err != nil {
			errOut.failureBlock("Не удалось определить место для данных агента", err, verbose,
				"Укажите файл параметром --config.",
			)
			return exitConfig
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	client, err := pairing.New(serverURL, nil, "myud/"+buildinfo.Version)
	if err != nil {
		errOut.failureBlock("Адрес сервера указан неверно", err, verbose,
			"Проверьте параметр --server.",
		)
		return exitError
	}
	result, err := client.Link(ctx, pairing.Options{
		Name:     name,
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Version:  buildinfo.Version,
		OnPrompt: func(prompt pairing.Prompt) {
			loginPrompt(out, prompt)
		},
	})
	if err != nil {
		return loginFailure(errOut, err, verbose)
	}

	st := &state.State{
		Server:   client.BaseURL(),
		AgentID:  result.AgentID,
		Token:    result.Token,
		WSURL:    result.WSURL,
		Name:     name,
		PairedAt: time.Now().UTC(),
	}
	if err := state.Save(configPath, st); err != nil {
		errOut.failureBlock("Не удалось сохранить привязку", err, verbose,
			"Запустите команду с правами администратора и попробуйте снова:",
			"  "+errOut.command("sudo myud login"),
		)
		return exitError
	}
	instructions := []string{"Название машины: " + out.bold(name), ""}
	if runtime.GOOS == "windows" {
		instructions = append(instructions, "Откройте myud-tray.exe, чтобы запустить агент.")
	} else {
		instructions = append(instructions, "Обычно агент запускается автоматически как служба.",
			"Запустить вручную: "+out.command("sudo myud run"))
	}
	out.successBlock("Машина привязана к MyUD", instructions...)
	if verbose {
		details := []string{
			"Файл с данными: " + configPath,
			"Сервер MyUD: " + st.Server,
		}
		if st.AgentID != "" {
			details = append(details, "Идентификатор агента: "+st.AgentID)
		}
		if st.WSURL != "" {
			details = append(details, "Адрес подключения: "+st.WSURL)
		}
		out.details(details...)
	}
	return exitOK
}

func loginPrompt(p printer, prompt pairing.Prompt) {
	p.title("Привязка машины к MyUD")
	fmt.Fprintln(p.w)
	hasComplete := prompt.VerificationURIComplete != ""
	target := prompt.VerificationURI
	if hasComplete {
		target = prompt.VerificationURIComplete
	}
	fmt.Fprintln(p.w, "  Откройте эту ссылку в браузере:")
	fmt.Fprintf(p.w, "    %s\n\n", p.link(target))
	if hasComplete {
		fmt.Fprintln(p.w, "  Войдите через Яндекс ID и подтвердите машину.")
		fmt.Fprintln(p.w, "  Если страница попросит код, введите:")
	} else {
		fmt.Fprintln(p.w, "  Войдите через Яндекс ID и введите код:")
	}
	fmt.Fprintf(p.w, "    %s\n", p.accent(prompt.UserCode))
	if prompt.ExpiresIn > 0 {
		fmt.Fprintf(p.w, "\n  Код действует %s.\n", formatValidForRu(prompt.ExpiresIn))
	}
	fmt.Fprintf(p.w, "\n  %s\n", p.dim("Ждём подтверждения в браузере…"))
}

func loginFailure(p printer, err error, verbose bool) int {
	switch {
	case errors.Is(err, context.Canceled):
		p.warningBlock("Привязка отменена",
			"Машина не привязана. Чтобы привязать её, запустите команду снова:",
			"  "+p.command("sudo myud login"),
		)
		return exitCanceled
	case errors.Is(err, context.DeadlineExceeded):
		p.failureBlock("Сервер MyUD не ответил вовремя", err, verbose,
			"Проверьте подключение к интернету и повторите попытку.",
		)
		return exitError
	case errors.Is(err, pairing.ErrDenied):
		p.failureBlock("Привязка отклонена", err, verbose,
			"Машина не привязана. Чтобы попробовать снова:",
			"  "+p.command("sudo myud login"),
		)
		return exitError
	case errors.Is(err, pairing.ErrExpired):
		p.failureBlock("Срок действия кода истёк", err, verbose,
			"Запустите привязку заново:",
			"  "+p.command("sudo myud login"),
		)
		return exitError
	case isNetworkError(err):
		p.failureBlock("Нет связи с сервером MyUD", err, verbose,
			"Проверьте подключение к интернету и повторите попытку.",
		)
		return exitError
	default:
		p.failureBlock("Не удалось привязать машину", err, verbose,
			"Повторите попытку позже.",
			"Если ошибка повторится, запустите команду с параметром --verbose",
			"и покажите вывод специалисту.",
		)
		return exitError
	}
}

func runAgent(args []string, stdout, stderr io.Writer) int {
	errOut := newPrinter(stderr)
	var (
		configPath string
		verbose    bool
	)
	fs := flag.NewFlagSet("myud run", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.StringVar(&configPath, "config", "", "файл с данными привязки")
	fs.BoolVar(&verbose, "verbose", false, "показать технические подробности")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			runUsage(stdout)
			return exitOK
		}
		return commandUsageFailure(errOut, "Не удалось разобрать параметры команды", "run")
	}
	if fs.NArg() != 0 {
		return commandUsageFailure(errOut, "Команда не принимает лишних аргументов", "run")
	}
	if configPath == "" {
		var err error
		configPath, err = state.DefaultPath()
		if err != nil {
			errOut.failureBlock("Не удалось определить место для данных агента", err, verbose,
				"Укажите файл параметром --config.",
			)
			return exitConfig
		}
	}

	st, err := state.Load(configPath)
	if err != nil {
		reportStateLoadFailure(errOut, err, "run", verbose)
		return exitConfig
	}
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	runner, err := agent.New(agent.Config{
		WSURL:              st.WSURL,
		Token:              st.Token,
		Version:            buildinfo.Version,
		Logger:             logger,
		OnConnectionChange: notifySystemd,
	})
	if err != nil {
		errOut.failureBlock("Данные привязки не подходят", err, verbose,
			"Привяжите машину заново:",
			"  "+errOut.command("sudo myud login"),
		)
		return exitConfig
	}

	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	logger.Info("Запуск MyUD Agent", "version", buildinfo.Version)
	if err := runner.Run(ctx); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if ctx.Err() != nil {
				return exitOK
			}
		}
		if errors.Is(err, agent.ErrUnauthorized) {
			errOut.failureBlock("Сервер отклонил данные привязки", err, verbose,
				"Привяжите машину заново:",
				"  "+errOut.command("sudo myud login"),
			)
			return exitConfig
		}
		errOut.failureBlock("Агент не смог продолжить работу", err, verbose,
			"Проверьте состояние службы:",
			"  "+errOut.command("sudo systemctl status myud.service --no-pager"),
		)
		return exitError
	}
	return exitOK
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	out := newPrinter(stdout)
	errOut := newPrinter(stderr)
	var (
		configPath string
		verbose    bool
	)
	fs := flag.NewFlagSet("myud status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.StringVar(&configPath, "config", "", "файл с данными привязки")
	fs.BoolVar(&verbose, "verbose", false, "показать технические подробности")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			statusUsage(stdout)
			return exitOK
		}
		return commandUsageFailure(errOut, "Не удалось разобрать параметры команды", "status")
	}
	if fs.NArg() != 0 {
		return commandUsageFailure(errOut, "Команда не принимает лишних аргументов", "status")
	}
	if configPath == "" {
		var err error
		configPath, err = state.DefaultPath()
		if err != nil {
			errOut.failureBlock("Не удалось определить место для данных агента", err, verbose,
				"Укажите файл параметром --config.",
			)
			return exitConfig
		}
	}

	st, err := state.Load(configPath)
	if err != nil {
		reportStateLoadFailure(errOut, err, "status", verbose)
		return exitError
	}
	out.title("MyUD Agent · Состояние")
	body := make([]string, 0, 4)
	if st.Name != "" {
		body = append(body, "Название машины: "+out.bold(st.Name))
	}
	if !st.PairedAt.IsZero() {
		body = append(body, "Дата привязки: "+formatDateRu(st.PairedAt))
	}
	if len(body) > 0 {
		body = append(body, "")
	}
	body = append(body,
		"Проверить, на связи ли машина, можно в разделе «Агенты»",
		"личного кабинета MyUD.",
	)
	out.successBlock("Машина привязана к MyUD", body...)
	if verbose {
		details := []string{"Файл с данными: " + configPath}
		if st.Server != "" {
			details = append(details, "Сервер MyUD: "+st.Server)
		}
		if st.AgentID != "" {
			details = append(details, "Идентификатор агента: "+st.AgentID)
		}
		if st.WSURL != "" {
			details = append(details, "Адрес подключения: "+st.WSURL)
		}
		out.details(details...)
	}
	return exitOK
}

func reportStateLoadFailure(p printer, err error, command string, verbose bool) {
	switch {
	case errors.Is(err, state.ErrNotLinked):
		p.failureBlock("Машина ещё не привязана к MyUD", err, verbose,
			"Привяжите её командой:",
			"  "+p.command("sudo myud login"),
		)
	case errors.Is(err, fs.ErrPermission):
		p.failureBlock("Нет доступа к данным агента", err, verbose,
			"Данные привязки защищены. Запустите команду с правами администратора:",
			"  "+p.command("sudo myud "+command),
		)
	default:
		p.failureBlock("Не удалось прочитать данные агента", err, verbose,
			"Повторите попытку. Если не поможет, привяжите машину заново:",
			"  "+p.command("sudo myud login"),
		)
	}
}

func commandUsageFailure(p printer, title, command string) int {
	p.failureBlock(title, nil, false,
		"Запустите справку по команде:",
		"  "+p.command("myud "+command+" --help"),
	)
	return exitUsage
}

func isNetworkError(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr)
}

func defaultName() string {
	name, err := os.Hostname()
	if err == nil {
		name = strings.TrimSpace(name)
		if name != "" {
			return name
		}
	}
	return "myud-agent"
}
