// Package ui prints pr-scout's terminal output. Everything goes to stderr,
// which git shows to the user during a push.
package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tylerlangties/pr-scout/internal/review"
)

// UI writes styled output to w.
type UI struct {
	w     io.Writer
	color bool
	tty   bool
	// in reads answers to prompts. It is the terminal itself, not stdin,
	// because git uses a hook's stdin for the list of refs being pushed.
	// Nil means prompts are unavailable (CI, GUI git clients).
	in *bufio.Reader
}

// New returns a UI on stderr, with color and animation only on a terminal.
func New() *UI {
	tty := isTerminal(os.Stderr)
	u := &UI{
		w:     os.Stderr,
		tty:   tty,
		color: tty && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb",
	}
	if tty && os.Getenv("CI") == "" {
		if f, err := openTerminal(); err == nil {
			u.in = bufio.NewReader(f) // left open for the life of the process
		}
	}
	return u
}

// NewWith builds a UI writing to w and reading answers from in (nil for
// no prompts). For tests.
func NewWith(w io.Writer, in io.Reader) *UI {
	u := &UI{w: w}
	if in != nil {
		u.in = bufio.NewReader(in)
	}
	return u
}

func openTerminal() (*os.File, error) {
	if runtime.GOOS == "windows" {
		return os.Open("CONIN$")
	}
	return os.Open("/dev/tty")
}

// Interactive reports whether prompts can be answered.
func (u *UI) Interactive() bool { return u.in != nil }

// Ask prints question and returns the trimmed answer. It returns "" when
// prompts are unavailable or input ends.
func (u *UI) Ask(question string) string {
	if u.in == nil {
		return ""
	}
	fmt.Fprint(u.w, u.style("? ", cyan, bold)+question+" ")
	line, err := u.in.ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(u.w)
		return ""
	}
	return strings.TrimSpace(line)
}

// Success writes a green check line.
func (u *UI) Success(format string, a ...any) {
	fmt.Fprintln(u.w, u.style("✔ "+fmt.Sprintf(format, a...), green))
}

// PR shows a drafted pull request description and how to use it.
func (u *UI) PR(title, body, savedTo, createCmd string) {
	fmt.Fprintf(u.w, "\n  %s\n\n", u.style("📝 Pull request draft", bold, cyan))
	fmt.Fprintf(u.w, "  %s\n\n", u.style(title, bold))
	for _, l := range strings.Split(strings.TrimSpace(body), "\n") {
		fmt.Fprintf(u.w, "  %s\n", l)
	}
	fmt.Fprintln(u.w)
	if savedTo != "" {
		fmt.Fprintf(u.w, "  %s %s\n", u.style("Saved to", dim), savedTo)
	}
	if createCmd != "" {
		fmt.Fprintf(u.w, "  %s\n  %s\n", u.style("After the push, open the PR with:", dim), createCmd)
	}
	fmt.Fprintln(u.w)
}

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

const (
	reset  = "\033[0m"
	bold   = "\033[1m"
	dim    = "\033[2m"
	red    = "\033[31m"
	yellow = "\033[33m"
	cyan   = "\033[36m"
	green  = "\033[32m"
)

func (u *UI) style(s string, codes ...string) string {
	if !u.color {
		return s
	}
	return strings.Join(codes, "") + s + reset
}

// Printf writes a plain line.
func (u *UI) Printf(format string, a ...any) { fmt.Fprintf(u.w, format+"\n", a...) }

// Info writes a dimmed status line.
func (u *UI) Info(format string, a ...any) {
	fmt.Fprintln(u.w, u.style(fmt.Sprintf(format, a...), dim))
}

// Warn writes a warning line.
func (u *UI) Warn(format string, a ...any) {
	fmt.Fprintln(u.w, u.style("⚠ "+fmt.Sprintf(format, a...), yellow))
}

// Error writes an error line.
func (u *UI) Error(format string, a ...any) {
	fmt.Fprintln(u.w, u.style("✖ "+fmt.Sprintf(format, a...), red))
}

// Header announces that a review is starting.
func (u *UI) Header(what, provider string) {
	fmt.Fprintf(u.w, "%s %s %s %s\n",
		u.style("🔍 pr-scout", bold, cyan),
		u.style("·", dim), what,
		u.style("· "+provider, dim))
}

// Spin shows an animated "Reviewing…" line with elapsed time until the
// returned stop function is called. Off a terminal it prints once.
func (u *UI) Spin(label string) (stop func()) {
	if !u.tty {
		fmt.Fprintln(u.w, label+"…")
		return func() {}
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	start := time.Now()
	go func() {
		defer wg.Done()
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			secs := int(time.Since(start).Seconds())
			fmt.Fprintf(u.w, "\r\033[K%s %s %s", u.style(frames[i%len(frames)], cyan), label+"…", u.style(fmt.Sprintf("(%ds)", secs), dim))
			select {
			case <-done:
				fmt.Fprint(u.w, "\r\033[K")
				return
			case <-t.C:
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// Report prints the findings and returns nothing; the caller decides
// whether to block.
func (u *UI) Report(r *review.Result, elapsed time.Duration) {
	if r.Summary != "" {
		fmt.Fprintf(u.w, "\n  %s\n", r.Summary)
	}
	stats := elapsed.Round(time.Second).String()
	if us := r.Usage.String(); us != "" {
		stats += " · " + us
	}
	if len(r.Findings) == 0 {
		fmt.Fprintf(u.w, "\n  %s %s\n\n", u.style("✔ No issues found", green, bold), u.style("("+stats+")", dim))
		return
	}
	fmt.Fprintln(u.w)
	for i, f := range r.Findings {
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		title := f.Title
		if f.Source != "" {
			title += u.style("  ["+f.Source+"]", dim)
		}
		fmt.Fprintf(u.w, "%s %s  %s  %s\n", u.style(fmt.Sprintf("%3d.", i+1), dim), u.badge(f.Severity), u.style(loc, bold), title)
		for _, l := range wrap(f.Detail, 76) {
			fmt.Fprintf(u.w, "             %s\n", u.style(l, dim))
		}
		if f.Suggestion != "" {
			for i, l := range wrap(f.Suggestion, 74) {
				prefix := "  "
				if i == 0 {
					prefix = "→ "
				}
				fmt.Fprintf(u.w, "             %s%s\n", u.style(prefix, cyan), l)
			}
		}
		fmt.Fprintln(u.w)
	}
	counts := map[review.Severity]int{}
	for _, f := range r.Findings {
		counts[f.Severity]++
	}
	fmt.Fprintf(u.w, "  %d high · %d medium · %d low  %s\n",
		counts[review.High], counts[review.Medium], counts[review.Low],
		u.style("("+stats+")", dim))
}

func (u *UI) badge(s review.Severity) string {
	switch s {
	case review.High:
		return u.style("✖ HIGH", red, bold)
	case review.Medium:
		return u.style("⚠ MED ", yellow, bold)
	default:
		return u.style("· LOW ", dim)
	}
}

// wrap breaks text into lines of at most width runes at word boundaries.
func wrap(text string, width int) []string {
	var lines []string
	for _, para := range strings.Split(strings.TrimSpace(text), "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			continue
		}
		line := words[0]
		for _, w := range words[1:] {
			if len([]rune(line))+1+len([]rune(w)) > width {
				lines = append(lines, line)
				line = w
				continue
			}
			line += " " + w
		}
		lines = append(lines, line)
	}
	return lines
}

// Writer returns where output goes.
func (u *UI) Writer() io.Writer { return u.w }
