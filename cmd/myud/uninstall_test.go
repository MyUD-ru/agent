package main

import (
	"bufio"
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestAskConfirmationUsesTwoSeparatePhrases(t *testing.T) {
	t.Parallel()
	scanner := bufio.NewScanner(strings.NewReader("да\nудалить всё\n"))
	var output bytes.Buffer
	printer := newPrinter(&output)

	if !askConfirmation(scanner, printer, "Первый вопрос: ", "да") {
		t.Fatal("first confirmation was rejected")
	}
	if !askConfirmation(scanner, printer, "Второй вопрос: ", "удалить всё") {
		t.Fatal("second confirmation was rejected")
	}
	if !strings.Contains(output.String(), "Первый вопрос: ") || !strings.Contains(output.String(), "Второй вопрос: ") {
		t.Fatalf("prompts were not printed: %q", output.String())
	}
}

func TestAskConfirmationAcceptsOnlyExactPhrase(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	printer := newPrinter(&output)

	for _, input := range []string{"нет\n", "да нет\n", "\n", ""} {
		scanner := bufio.NewScanner(strings.NewReader(input))
		if askConfirmation(scanner, printer, "Вопрос: ", "да") {
			t.Fatalf("confirmation accepted input %q", input)
		}
	}
}

func TestRequireInteractiveTerminalRejectsPipe(t *testing.T) {
	t.Parallel()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	defer reader.Close()
	defer writer.Close()

	if requireInteractiveTerminal(reader) {
		t.Fatal("pipe was accepted as an interactive terminal")
	}
	if !requireInteractiveTerminal(strings.NewReader("")) {
		t.Fatal("injected reader was rejected")
	}
}

func TestStateServerURLFallsBackToWebSocketHost(t *testing.T) {
	t.Parallel()
	if got := stateServerURL("", "wss://myud.ru/agent/ws"); got != "https://myud.ru" {
		t.Fatalf("stateServerURL fallback = %q", got)
	}
	if got := stateServerURL("https://example.test", "wss://ignored/agent/ws"); got != "https://example.test" {
		t.Fatalf("stateServerURL explicit = %q", got)
	}
	if got := stateServerURL("", "not-a-url"); got != "" {
		t.Fatalf("stateServerURL invalid = %q", got)
	}
}
