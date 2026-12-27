package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

type printer struct {
	w     io.Writer
	color bool
}

type flagHelp struct {
	label       string
	description string
}

func newPrinter(w io.Writer) printer {
	return printer{w: w, color: colorEnabled(w)}
}

func colorEnabled(w io.Writer) bool {
	if _, ok := os.LookupEnv("NO_COLOR"); ok {
		return false
	}
	if force, ok := os.LookupEnv("CLICOLOR_FORCE"); ok && force != "" && force != "0" {
		return true
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	file, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func (p printer) style(code, text string) string {
	if !p.color || text == "" {
		return text
	}
	return code + text + ansiReset
}

func (p printer) bold(text string) string    { return p.style(ansiBold, text) }
func (p printer) dim(text string) string     { return p.style(ansiDim, text) }
func (p printer) success(text string) string { return p.style(ansiGreen+ansiBold, text) }
func (p printer) failure(text string) string { return p.style(ansiRed+ansiBold, text) }
func (p printer) warning(text string) string { return p.style(ansiYellow+ansiBold, text) }
func (p printer) command(text string) string { return p.style(ansiCyan, text) }
func (p printer) accent(text string) string  { return p.style(ansiCyan+ansiBold, text) }
func (p printer) link(text string) string    { return p.accent(text) }

func (p printer) title(text string) {
	width := utf8.RuneCountInString(text) + 2
	fmt.Fprintf(p.w, "\n  %s\n  %s\n", p.bold(text), p.dim(strings.Repeat("─", width)))
}

func (p printer) successBlock(title string, body ...string) {
	p.block(p.success("✓"), title, body...)
}

func (p printer) failureBlock(title string, cause error, verbose bool, body ...string) {
	if verbose && cause != nil {
		body = append(body, p.dim("Причина: "+cause.Error()))
	}
	p.block(p.failure("✗"), title, body...)
}

func (p printer) warningBlock(title string, body ...string) {
	p.block(p.warning("!"), title, body...)
}

func (p printer) block(mark, title string, body ...string) {
	fmt.Fprintf(p.w, "\n  %s %s\n", mark, p.bold(title))
	for _, line := range body {
		if line == "" {
			fmt.Fprintln(p.w)
			continue
		}
		fmt.Fprintf(p.w, "    %s\n", line)
	}
	fmt.Fprintln(p.w)
}

func (p printer) details(lines ...string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(p.w, "  %s\n", p.dim("Подробности:"))
	for _, line := range lines {
		fmt.Fprintf(p.w, "    %s\n", p.dim(line))
	}
	fmt.Fprintln(p.w)
}

func (p printer) item(label, description string, width int) {
	padding := width - utf8.RuneCountInString(label)
	if padding < 0 {
		padding = 0
	}
	fmt.Fprintf(p.w, "    %s%s  %s\n", p.command(label), strings.Repeat(" ", padding), description)
}

func (p printer) flags(invocation string, flags []flagHelp) {
	fmt.Fprintln(p.w, "  Использование:")
	fmt.Fprintf(p.w, "    %s\n\n", p.command(invocation))
	fmt.Fprintln(p.w, "  Параметры:")
	width := 0
	for _, flag := range flags {
		if n := utf8.RuneCountInString(flag.label); n > width {
			width = n
		}
	}
	for _, flag := range flags {
		p.item(flag.label, flag.description, width)
	}
}

var russianMonths = [...]string{
	"января", "февраля", "марта", "апреля", "мая", "июня",
	"июля", "августа", "сентября", "октября", "ноября", "декабря",
}

func formatDateRu(t time.Time) string {
	local := t.Local()
	return fmt.Sprintf(
		"%d %s %d, %02d:%02d",
		local.Day(),
		russianMonths[local.Month()-1],
		local.Year(),
		local.Hour(),
		local.Minute(),
	)
}

func pluralRu(n int, one, few, many string) string {
	if n < 0 {
		n = -n
	}
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return many
	case n%10 == 1:
		return one
	case n%10 >= 2 && n%10 <= 4:
		return few
	default:
		return many
	}
}

func formatValidForRu(d time.Duration) string {
	if d < time.Minute {
		return "меньше минуты"
	}
	minutes := int(d / time.Minute)
	hours := minutes / 60
	rest := minutes % 60
	if hours > 0 {
		text := fmt.Sprintf("%d %s", hours, pluralRu(hours, "час", "часа", "часов"))
		if rest > 0 {
			text += fmt.Sprintf(" %d %s", rest, pluralRu(rest, "минуту", "минуты", "минут"))
		}
		return text
	}
	return fmt.Sprintf("%d %s", minutes, pluralRu(minutes, "минуту", "минуты", "минут"))
}
