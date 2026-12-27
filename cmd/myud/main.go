package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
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
			fmt.Fprintln(stderr, "myud: version takes no arguments")
			return exitUsage
		}
		fmt.Fprintf(stdout, "myud %s\n", buildinfo.Version)
		return exitOK
	case "login":
		return runLogin(args[1:], stdout, stderr)
	case "run":
		return runAgent(args[1:], stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "myud: unknown command %q\n\n", args[0])
		usage(stderr)
		return exitUsage
	}
}

func usage(w io.Writer) {
	fmt.Fprint(w, `myud — MyUD Agent

Usage:
  myud login [--server URL] [--name NAME] [--config PATH]
  myud run [--config PATH]
  myud status [--config PATH]
  myud version

Environment:
  MYUD_CONFIG  path to pairing state (default: platform-specific)
  MYUD_SERVER  default pairing server URL

The agent connects outbound only. It never opens a listening port and does
not persist the target list; targets are received from the hub over the
authenticated control stream after login.
`)
}

func runLogin(args []string, stdout, stderr io.Writer) int {
	configPath, err := state.DefaultPath()
	if err != nil {
		fmt.Fprintf(stderr, "myud: %v\n", err)
		return exitConfig
	}
	serverURL := defaultServer
	if envServer := strings.TrimSpace(os.Getenv("MYUD_SERVER")); envServer != "" {
		serverURL = envServer
	}
	name := defaultName()

	fs := flag.NewFlagSet("myud login", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&serverURL, "server", serverURL, "pairing server URL")
	fs.StringVar(&name, "name", name, "agent name shown in MyUD")
	fs.StringVar(&configPath, "config", configPath, "path to pairing state")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "myud: login takes no positional arguments")
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	client, err := pairing.New(serverURL, nil, "myud/"+buildinfo.Version)
	if err != nil {
		fmt.Fprintf(stderr, "myud: login: %v\n", err)
		return exitError
	}
	result, err := client.Link(ctx, pairing.Options{
		Name:     name,
		Platform: runtime.GOOS,
		Arch:     runtime.GOARCH,
		Version:  buildinfo.Version,
		OnPrompt: func(prompt pairing.Prompt) {
			fmt.Fprintln(stdout, "Open this page, sign in with Yandex ID and enter the code:")
			fmt.Fprintf(stdout, "  %s\n", prompt.VerificationURI)
			if prompt.VerificationURIComplete != "" {
				fmt.Fprintf(stdout, "Direct link: %s\n", prompt.VerificationURIComplete)
			}
			fmt.Fprintf(stdout, "Code: %s\n", prompt.UserCode)
			fmt.Fprintln(stdout, "Waiting for confirmation...")
		},
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(stderr, "myud: login canceled")
			return exitCanceled
		}
		switch {
		case errors.Is(err, pairing.ErrDenied):
			fmt.Fprintln(stderr, "myud: pairing was denied")
		case errors.Is(err, pairing.ErrExpired):
			fmt.Fprintln(stderr, "myud: pairing code expired; run login again")
		default:
			fmt.Fprintf(stderr, "myud: login: %v\n", err)
		}
		return exitError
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
		fmt.Fprintf(stderr, "myud: save state: %v\n", err)
		return exitError
	}
	if result.AgentID != "" {
		fmt.Fprintf(stdout, "Linked agent %s.\n", result.AgentID)
	} else {
		fmt.Fprintln(stdout, "Linked.")
	}
	fmt.Fprintf(stdout, "State saved to %s.\nStart the agent with: myud run\n", configPath)
	return exitOK
}

func runAgent(args []string, stderr io.Writer) int {
	configPath, err := state.DefaultPath()
	if err != nil {
		fmt.Fprintf(stderr, "myud: %v\n", err)
		return exitConfig
	}
	fs := flag.NewFlagSet("myud run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&configPath, "config", configPath, "path to pairing state")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "myud: run takes no positional arguments")
		return exitUsage
	}

	st, err := state.Load(configPath)
	if err != nil {
		if errors.Is(err, state.ErrNotLinked) {
			fmt.Fprintf(stderr, "myud: not linked (%s); run: myud login\n", configPath)
			return exitConfig
		}
		fmt.Fprintf(stderr, "myud: load state: %v\n", err)
		return exitConfig
	}
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	runner, err := agent.New(agent.Config{
		WSURL:              st.WSURL,
		Token:              st.Token,
		Version:            buildinfo.Version,
		Logger:             logger,
		OnConnectionChange: notifySystemd,
	})
	if err != nil {
		fmt.Fprintf(stderr, "myud: invalid pairing state: %v\n", err)
		return exitConfig
	}

	ctx, stop := signal.NotifyContext(context.Background(), shutdownSignals...)
	defer stop()
	logger.Info("starting MyUD Agent", "version", buildinfo.Version)
	if err := runner.Run(ctx); err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if ctx.Err() != nil {
				return exitOK
			}
		}
		if errors.Is(err, agent.ErrUnauthorized) {
			fmt.Fprintln(stderr, "myud: agent credentials were rejected; link it again with: myud login")
			return exitConfig
		}
		fmt.Fprintf(stderr, "myud: agent: %v\n", err)
		return exitError
	}
	return exitOK
}

func runStatus(args []string, stdout, stderr io.Writer) int {
	configPath, err := state.DefaultPath()
	if err != nil {
		fmt.Fprintf(stderr, "myud: %v\n", err)
		return exitConfig
	}
	fs := flag.NewFlagSet("myud status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&configPath, "config", configPath, "path to pairing state")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, "myud: status takes no positional arguments")
		return exitUsage
	}
	st, err := state.Load(configPath)
	if err != nil {
		if errors.Is(err, state.ErrNotLinked) {
			fmt.Fprintf(stderr, "myud: not linked; run: myud login\n")
			return exitError
		}
		fmt.Fprintf(stderr, "myud: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "Config: %s\n", configPath)
	fmt.Fprintf(stdout, "Server: %s\n", st.Server)
	if st.AgentID != "" {
		fmt.Fprintf(stdout, "Agent:  %s\n", st.AgentID)
	}
	if st.Name != "" {
		fmt.Fprintf(stdout, "Name:   %s\n", st.Name)
	}
	if !st.PairedAt.IsZero() {
		fmt.Fprintf(stdout, "Linked: %s\n", st.PairedAt.Format(time.RFC3339))
	}
	fmt.Fprintf(stdout, "WS:     %s\n", st.WSURL)
	fmt.Fprintln(stdout, "Live connection state is reported in the service log.")
	return exitOK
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
