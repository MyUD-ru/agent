package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MyUD-ru/agent/internal/pairing"
	"github.com/MyUD-ru/agent/internal/state"
)

func TestVersion(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("version exit code = %d, want %d", code, exitOK)
	}
	if got := stdout.String(); got != "MyUD Agent · версия dev\n" {
		t.Fatalf("version output = %q", got)
	}
}

func TestHelpIsRussianAndPlainWhenPiped(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("help exit code = %d, want %d; stderr: %s", code, exitOK, stderr.String())
	}
	got := stdout.String()
	for _, want := range []string{"Команды", "Привязать машину", "update", "uninstall", "MYUD_CONFIG", "MYUD_SERVER"} {
		if !strings.Contains(got, want) {
			t.Fatalf("help output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Usage:") || strings.Contains(got, "Environment:") {
		t.Fatalf("help output still contains English headings:\n%s", got)
	}
	if strings.Contains(got, "\x1b[") {
		t.Fatalf("help output contains color codes when stdout is not a terminal:\n%q", got)
	}
}

func TestSubcommandHelp(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"login", "run", "status", "update", "uninstall"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			if code := run([]string{command, "--help"}, &stdout, &stderr); code != exitOK {
				t.Fatalf("%s --help exit code = %d, want %d; stderr: %s", command, code, exitOK, stderr.String())
			}
			if !strings.Contains(stdout.String(), "Использование:") || !strings.Contains(stdout.String(), "Параметры:") {
				t.Fatalf("%s --help output = %q", command, stdout.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("%s --help wrote to stderr: %q", command, stderr.String())
			}
		})
	}
}

func TestUnknownCommandIsFriendly(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"bogus"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("unknown command exit code = %d, want %d", code, exitUsage)
	}
	got := stderr.String()
	for _, want := range []string{"Неизвестная команда «bogus»", "myud help", "Команды"} {
		if !strings.Contains(got, want) {
			t.Fatalf("unknown command output does not contain %q:\n%s", want, got)
		}
	}
}

func TestFlagParseErrorIsFriendly(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"status", "--unknown"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("bad flag exit code = %d, want %d", code, exitUsage)
	}
	got := stderr.String()
	for _, want := range []string{"Не удалось разобрать параметры команды", "myud status --help"} {
		if !strings.Contains(got, want) {
			t.Fatalf("flag error output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "flag provided but not defined") {
		t.Fatalf("flag error leaks the Go flag message:\n%s", got)
	}
}

func TestRunWithoutLinkDoesNotConnect(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	var stdout, stderr bytes.Buffer
	code := run([]string{"run", "--config", path}, &stdout, &stderr)
	if code != exitConfig {
		t.Fatalf("run exit code = %d, want %d; stderr: %s", code, exitConfig, stderr.String())
	}
	got := stderr.String()
	if !strings.Contains(got, "не привязана") {
		t.Fatalf("run stderr = %q, want a not-linked message", got)
	}
	if !strings.Contains(got, "sudo myud login") {
		t.Fatalf("run stderr = %q, want a login hint", got)
	}
	if strings.Contains(got, path) || strings.Contains(got, "no such file") {
		t.Fatalf("run stderr leaks technical details by default: %q", got)
	}
}

func TestStatusDoesNotPrintToken(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	const secret = "must-not-appear"
	if err := state.Save(path, &state.State{
		Server:   "https://myud.ru",
		AgentID:  "agent-1",
		Token:    secret,
		WSURL:    "wss://connect.myud.ru/agent/ws",
		Name:     "home-server",
		PairedAt: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"status", "--config", path}, &stdout, &stderr); code != exitOK {
		t.Fatalf("status exit code = %d; stderr: %s", code, stderr.String())
	}
	got := stdout.String()
	if strings.Contains(got, secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("status output leaked the token: stdout=%q stderr=%q", got, stderr.String())
	}
	for _, want := range []string{"Машина привязана к MyUD", "home-server", "Дата привязки"} {
		if !strings.Contains(got, want) {
			t.Fatalf("status output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, path) || strings.Contains(got, "https://") || strings.Contains(got, "wss://") {
		t.Fatalf("status output leaks technical details without --verbose:\n%s", got)
	}
	if strings.Contains(got, "agent-1") {
		t.Fatalf("status output shows the agent id without --verbose:\n%s", got)
	}
}

func TestStatusVerboseShowsTechnicalDetails(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	const secret = "must-not-appear"
	if err := state.Save(path, &state.State{
		Server:   "https://myud.ru",
		AgentID:  "agent-1",
		Token:    secret,
		WSURL:    "wss://connect.myud.ru/agent/ws",
		Name:     "home-server",
		PairedAt: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"status", "--config", path, "--verbose"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("status --verbose exit code = %d; stderr: %s", code, stderr.String())
	}
	got := stdout.String()
	for _, want := range []string{
		"Подробности:",
		"Файл с данными: " + path,
		"Сервер MyUD: https://myud.ru",
		"Идентификатор агента: agent-1",
		"Адрес подключения: wss://connect.myud.ru/agent/ws",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("verbose status output does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("verbose status output leaked the token: stdout=%q stderr=%q", got, stderr.String())
	}
}

func TestStatusMissingLinkIsFriendly(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "agent.json")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"status", "--config", path}, &stdout, &stderr); code != exitError {
		t.Fatalf("status exit code = %d, want %d", code, exitError)
	}
	got := stderr.String()
	for _, want := range []string{"Машина ещё не привязана", "sudo myud login"} {
		if !strings.Contains(got, want) {
			t.Fatalf("status stderr does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, path) || strings.Contains(got, "no such file") {
		t.Fatalf("status stderr leaks technical details by default: %q", got)
	}
}

func TestLoginPromptShowsLinkAndCode(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	loginPrompt(newPrinter(&stdout), pairing.Prompt{
		UserCode:                "ABCD-EFGH",
		VerificationURI:         "https://myud.ru/agent/link",
		VerificationURIComplete: "https://myud.ru/agent/link?code=ABCD-EFGH",
		ExpiresIn:               10 * time.Minute,
	})
	got := stdout.String()
	for _, want := range []string{
		"Откройте эту ссылку в браузере:",
		"https://myud.ru/agent/link?code=ABCD-EFGH",
		"ABCD-EFGH",
		"Код действует 10 минут.",
		"Ждём подтверждения",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("login prompt does not contain %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "https://myud.ru/agent/link\n") {
		t.Fatalf("login prompt should show one link, not both:\n%s", got)
	}
}

func TestFormatValidForRu(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		duration time.Duration
		want     string
	}{
		{30 * time.Second, "меньше минуты"},
		{time.Minute, "1 минуту"},
		{2 * time.Minute, "2 минуты"},
		{5 * time.Minute, "5 минут"},
		{10 * time.Minute, "10 минут"},
		{time.Hour, "1 час"},
		{90 * time.Minute, "1 час 30 минут"},
	} {
		if got := formatValidForRu(tc.duration); got != tc.want {
			t.Fatalf("formatValidForRu(%s) = %q, want %q", tc.duration, got, tc.want)
		}
	}
}

func TestStatePermissionErrorIsExplained(t *testing.T) {
	t.Parallel()
	err := &os.PathError{Op: "stat", Path: "/var/lib/myud/agent.json", Err: fs.ErrPermission}

	var plain bytes.Buffer
	reportStateLoadFailure(newPrinter(&plain), err, "status", false)
	got := plain.String()
	for _, want := range []string{"Нет доступа к данным агента", "sudo myud status"} {
		if !strings.Contains(got, want) {
			t.Fatalf("permission error output does not contain %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"permission denied", "/var/lib/myud/agent.json", "stat state"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("permission error output leaks %q by default:\n%s", unwanted, got)
		}
	}

	var verbose bytes.Buffer
	reportStateLoadFailure(newPrinter(&verbose), err, "status", true)
	got = verbose.String()
	if !strings.Contains(got, "Причина:") || !strings.Contains(got, "/var/lib/myud/agent.json") {
		t.Fatalf("verbose permission error output does not show the cause:\n%s", got)
	}
}
