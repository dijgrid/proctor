// Package ui formats what the tool prints. The same output has to read well in
// a terminal, in an agent's captured output and behind git's "remote: " prefix.
package ui

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// TailLines is how much of a failing check's output is shown.
const TailLines = 40

// heartbeat is how often a long check reports in where a line cannot be redrawn.
const heartbeat = 30 * time.Second

// Printer writes formatted output. Every symbol it uses is two columns wide in
// a terminal, so that the text after it lines up.
type Printer struct {
	w     io.Writer
	color bool
	live  bool // The running line can be redrawn.
	mu    sync.Mutex
}

// New returns a Printer for f, with color if f is a terminal that supports it.
// NO_COLOR turns color off and CLICOLOR_FORCE turns it on.
func New(f *os.File) *Printer {
	tty := IsTerminal(f) && os.Getenv("TERM") != "dumb" && enableANSI(f)
	force := os.Getenv("CLICOLOR_FORCE")
	color := tty || (force != "" && force != "0")
	if os.Getenv("NO_COLOR") != "" {
		color = false
	}
	return &Printer{w: f, color: color, live: tty}
}

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool { return term.IsTerminal(int(f.Fd())) }

func (p *Printer) Writer() io.Writer { return p.w }

// Colorful reports whether the output has colors.
func (p *Printer) Colorful() bool { return p.color }

// Plain returns a writer for output that was formatted elsewhere. It drops the
// colors if this Printer has none.
func (p *Printer) Plain() io.Writer { return plain{p} }

type plain struct{ p *Printer }

func (w plain) Write(data []byte) (int, error) {
	text := string(data)
	if !w.p.color {
		text = Strip(text)
	}
	_, err := io.WriteString(w.p.w, text)
	return len(data), err
}

// Strip removes colors and other terminal control sequences.
func Strip(text string) string { return ansiRE.ReplaceAllString(text, "") }

func (p *Printer) style(code, s string) string {
	if !p.color || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (p *Printer) Bold(s string) string  { return p.style("1", s) }
func (p *Printer) Dim(s string) string   { return p.style("2", s) }
func (p *Printer) Red(s string) string   { return p.style("1;31", s) }
func (p *Printer) Green(s string) string { return p.style("1;32", s) }
func (p *Printer) Cyan(s string) string  { return p.style("36", s) }

func (p *Printer) Blank() { fmt.Fprintln(p.w) }

// Title starts the output of a command.
func (p *Printer) Title(action, project string) {
	fmt.Fprintf(p.w, "🎓 %s %s\n", p.Bold(action), p.Dim("· "+project))
}

// Line prints an indented line.
func (p *Printer) Line(s string) { fmt.Fprintln(p.w, "   "+s) }

// Item prints a line that starts with a symbol.
func (p *Printer) Item(symbol, s string) { fmt.Fprintf(p.w, "%s %s\n", symbol, s) }

func (p *Printer) Good(s string) { p.Item("✅", p.Green(s)) }
func (p *Printer) Bad(s string)  { p.Item("❌", p.Red(s)) }
func (p *Printer) Warn(s string) { p.Item("🚧", s) }

// Steps prints commands to copy, under a heading that says what they do.
func (p *Printer) Steps(heading string, commands ...string) {
	p.Item("💡", heading)
	for _, c := range commands {
		p.Line("  " + p.Cyan(c))
	}
}

// Running shows that a check is in progress until the returned function is called.
func (p *Printer) Running(name string, width int) (stop func()) {
	start := time.Now()
	every := heartbeat
	if p.live {
		every = time.Second
	}
	draw := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		elapsed := p.Dim(Duration(time.Since(start).Truncate(time.Second)))
		if p.live {
			fmt.Fprintf(p.w, "\r\x1b[2K   ⏳ %-*s  %s", width, name, elapsed)
		} else {
			fmt.Fprintf(p.w, "   ⏳ %-*s  still running after %s\n", width, name, elapsed)
		}
	}
	if p.live {
		draw()
	}
	done, finished := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				draw()
			case <-done:
				return
			}
		}
	}()
	return func() {
		close(done)
		<-finished
		if p.live {
			fmt.Fprint(p.w, "\r\x1b[2K")
		}
	}
}

// Command introduces a check whose output is shown in full.
func (p *Printer) Command(name, command string) {
	fmt.Fprintf(p.w, "   🔎 %s  %s\n", p.Bold(name), p.Cyan(command))
}

func (p *Printer) Finished(name string, width int, ok bool, d time.Duration) {
	symbol := "✅"
	if !ok {
		symbol = "❌"
	}
	fmt.Fprintf(p.w, "   %s %-*s  %s\n", symbol, width, name, p.Dim(Duration(d)))
}

func (p *Printer) Skipped(name string, width int) {
	fmt.Fprintf(p.w, "   ⏩ %s\n", p.Dim(fmt.Sprintf("%-*s  not run", width, name)))
}

// Output shows the end of a failed check's output.
func (p *Printer) Output(text string) {
	lines, hidden := Tail(text, TailLines)
	if len(lines) == 0 {
		p.Line(p.Dim("(it printed nothing)"))
		return
	}
	if hidden > 0 {
		p.Line(p.Dim(fmt.Sprintf("… %s above", Count(hidden, "more line"))))
	}
	for _, line := range lines {
		p.Line(p.Dim("│ ") + line)
	}
}

// Diff shows a diff in full. Anything that could disguise it, such as control
// characters and marks that reorder text, is shown as an escape code.
func (p *Printer) Diff(text string) {
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		var safe strings.Builder
		for _, r := range line {
			if r == '\t' || strconv.IsPrint(r) {
				safe.WriteRune(r)
			} else {
				safe.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
			}
		}
		line = safe.String()
		switch {
		case strings.HasPrefix(line, "diff "):
			line = p.Bold(line)
		case strings.HasPrefix(line, "+"):
			line = p.style("32", line)
		case strings.HasPrefix(line, "-"):
			line = p.style("31", line)
		case strings.HasPrefix(line, "@@"):
			line = p.Cyan(line)
		}
		p.Line(line)
	}
}

// ansiRE matches terminal control sequences.
var ansiRE = regexp.MustCompile("\x1b(\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(\x07|\x1b\\\\)?|[@-Z\\\\-_])")

// Tail returns the last n lines of text as a terminal would have left them,
// and how many lines came before.
func Tail(text string, n int) (lines []string, hidden int) {
	text = strings.TrimRight(Strip(text), " \t\r\n")
	if text == "" {
		return nil, 0
	}
	lines = strings.Split(text, "\n")
	if len(lines) > n {
		hidden = len(lines) - n
		lines = lines[hidden:]
	}
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		// A progress bar redraws its line after each carriage return.
		lines[i] = line[strings.LastIndex(line, "\r")+1:]
	}
	return lines, hidden
}

// Duration formats d with no more precision than is useful.
func Duration(d time.Duration) string {
	if d < 9950*time.Millisecond {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	s := int(d.Round(time.Second).Seconds())
	if s < 60 {
		return fmt.Sprintf("%ds", s)
	}
	return fmt.Sprintf("%dm%02ds", s/60, s%60)
}

// Count formats a number with its noun, such as "1 check" or "3 checks".
func Count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
