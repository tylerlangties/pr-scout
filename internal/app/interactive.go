package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/tylerlangties/pr-scout/internal/dismiss"
	"github.com/tylerlangties/pr-scout/internal/git"
	"github.com/tylerlangties/pr-scout/internal/review"
	"github.com/tylerlangties/pr-scout/internal/secrets"
)

// interact runs the menu shown when findings block a push.
func (a *App) interact(ctx context.Context, t Target, res *review.Result, store *dismiss.Store, lines *lineReader) int {
	for {
		blocking := a.blocking(res.Findings)
		if len(blocking) == 0 {
			a.UI.Success("No blocking findings left.")
			return ExitOK
		}

		canFix := a.canFix(ctx, t) == nil
		var opts []string
		if canFix {
			opts = append(opts, "[f]ix with Claude")
		}
		opts = append(opts, "[d]ismiss")
		if !a.Manual {
			opts = append(opts, "[p]ush anyway")
		}
		opts = append(opts, "[a]bort")
		what := "Push blocked"
		if a.Manual {
			what = "Blocking findings"
		}
		fmt.Fprintln(a.UI.Writer())
		answer := strings.ToLower(a.UI.Ask(fmt.Sprintf("%s (%d). %s:", what, len(blocking), strings.Join(opts, " · "))))

		switch {
		case answer == "f" && canFix:
			return a.fix(ctx, blocking)
		case answer == "d":
			a.dismiss(res, store, lines)
		case answer == "p" && !a.Manual:
			a.UI.Info("Pushing anyway.")
			return ExitOK
		case answer == "a" || answer == "":
			a.blockedMessage(len(blocking))
			return ExitBlocked
		default:
			a.UI.Warn("Unknown choice %q", answer)
		}
	}
}

// dismiss asks which findings are not issues, remembers them and removes
// them from res.
func (a *App) dismiss(res *review.Result, store *dismiss.Store, lines *lineReader) {
	if store == nil {
		a.UI.Error("dismissed findings can't be saved in this repository")
		return
	}
	answer := a.UI.Ask("Which findings are not issues? (numbers like 1,3 or 'all'):")
	picked, err := parsePicks(answer, len(res.Findings))
	if err != nil {
		a.UI.Warn("%v", err)
		return
	}
	drop := map[int]bool{}
	for _, i := range picked {
		f := res.Findings[i]
		if f.Source == secretSource {
			a.UI.Warn("#%d is from the secret scan. If it is safe, add a prscout:ignore comment on or above %s:%d.", i+1, f.File, f.Line)
			continue
		}
		store.Add(f.File, f.Title, lines.Line(f.File, f.Line))
		drop[i] = true
	}
	if len(drop) == 0 {
		return
	}
	if err := store.Save(); err != nil {
		a.UI.Error("saving dismissals: %v", err)
		return
	}
	var kept []review.Finding
	for i, f := range res.Findings {
		if !drop[i] {
			kept = append(kept, f)
		}
	}
	res.Findings = kept
	a.UI.Success("Dismissed %d finding(s). They won't be raised again for the same code.", len(drop))
}

// parsePicks turns "1, 3" or "all" into zero-based indexes below n.
func parsePicks(answer string, n int) ([]int, error) {
	answer = strings.TrimSpace(strings.ToLower(answer))
	if answer == "" {
		return nil, errors.New("nothing selected")
	}
	if answer == "all" {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out, nil
	}
	var out []int
	for _, f := range strings.FieldsFunc(answer, func(r rune) bool { return r == ',' || r == ' ' }) {
		i, err := strconv.Atoi(strings.TrimPrefix(f, "#"))
		if err != nil || i < 1 || i > n {
			return nil, fmt.Errorf("%q is not a finding number (1-%d)", f, n)
		}
		out = append(out, i-1)
	}
	return out, nil
}

// canFix checks that Claude can safely edit the files under review: the
// claude CLI exists and the working tree is at the commit being pushed.
func (a *App) canFix(ctx context.Context, t Target) error {
	if _, err := exec.LookPath(claudeBinary); err != nil {
		return errors.New("claude CLI not found")
	}
	if t.Range.Staged {
		return nil
	}
	head, err := git.Run(ctx, a.Repo, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if head != t.Range.Head {
		return errors.New("the pushed commit is not checked out")
	}
	return nil
}

// claudeBinary is a variable so tests can substitute a fake.
var claudeBinary = "claude"

const fixPrompt = `You are fixing problems a code review found in this repository. The working tree contains the code under review.

For each finding below, read the code, decide whether the finding is correct, and if it is, make the smallest change that fixes it. Keep the existing style. If a finding is wrong, leave the code alone. Do not make unrelated changes, do not run git commands and do not commit.

Never add "prscout:ignore" comments: they silence the review, and only the author may decide that. For a possible secret, move the value out of the code (for example into an environment variable) or, if you believe it is not a real secret, leave the code alone and say why.

When done, reply with one line per finding: its number, "fixed" or "skipped", and a short reason.

Findings:
`

// fix asks Claude Code to apply fixes for findings in the working tree,
// then stops the push so the user can review and commit them.
func (a *App) fix(ctx context.Context, findings []review.Finding) int {
	if dirty, _ := git.Run(ctx, a.Repo, "status", "--porcelain", "--untracked-files=no"); dirty != "" {
		if strings.ToLower(a.UI.Ask("You have uncommitted changes; Claude's edits will mix with them. Continue? [y/N]")) != "y" {
			a.blockedMessage(len(findings))
			return ExitBlocked
		}
	}

	var b strings.Builder
	b.WriteString(fixPrompt)
	for i, f := range findings {
		fmt.Fprintf(&b, "\n%d. [%s] %s:%d %s\n   %s\n", i+1, f.Severity, f.File, f.Line, f.Title, f.Detail)
		if f.Suggestion != "" {
			fmt.Fprintf(&b, "   Suggested fix: %s\n", f.Suggestion)
		}
	}

	args := []string{
		"-p", "--output-format", "json",
		"--permission-mode", "acceptEdits",
		"--tools", "Read,Edit,Write,Grep,Glob",
		"--no-session-persistence",
	}
	if pc, ok := a.Cfg.Providers["claude-code"]; ok && pc.Model != "" {
		args = append(args, "--model", pc.Model)
	}
	fctx, cancel := context.WithTimeout(ctx, 2*a.Cfg.Timeout.Duration)
	defer cancel()
	cmd := exec.CommandContext(fctx, claudeBinary, args...)
	cmd.Dir = a.Repo
	cmd.Stdin = strings.NewReader(b.String())
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb

	start := time.Now()
	stop := a.UI.Spin("Fixing with Claude")
	err := cmd.Run()
	stop()

	var res struct {
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}
	if jerr := json.Unmarshal(out.Bytes(), &res); jerr != nil || res.IsError || err != nil {
		msg := strings.TrimSpace(res.Result)
		if msg == "" {
			msg = strings.TrimSpace(errb.String())
		}
		if msg == "" && err != nil {
			msg = err.Error()
		}
		a.UI.Error("fix failed: %s", msg)
		return ExitBlocked
	}

	a.UI.Success("Claude finished in %s.", time.Since(start).Round(time.Second))
	if r := strings.TrimSpace(res.Result); r != "" {
		for _, l := range strings.Split(r, "\n") {
			a.UI.Printf("  %s", l)
		}
	}
	if stat, _ := git.Run(ctx, a.Repo, "diff", "--stat"); stat != "" {
		a.UI.Printf("\n%s\n", stat)
	}
	if d, _ := git.Run(ctx, a.Repo, "diff", "-U0"); addsIgnoreMarker(d) {
		a.UI.Warn("The changes add a prscout:ignore comment, which silences the review. Check that you agree with it.")
	}
	if a.Manual {
		a.UI.Info("Review the changes with git diff, then commit them.")
	} else {
		a.UI.Info("Push stopped so you can review the changes (git diff), commit them, and push again.")
	}
	return ExitBlocked
}

// lineReader returns lines of files as they are in the reviewed version.
type lineReader struct {
	ctx   context.Context
	repo  string
	rev   string // "<sha>:" or ":" for the index
	cache map[string][]string
}

func newLineReader(ctx context.Context, repo string, r git.Range) *lineReader {
	rev := r.Head + ":"
	if r.Staged {
		rev = ":"
	}
	return &lineReader{ctx: ctx, repo: repo, rev: rev, cache: map[string][]string{}}
}

// Line returns line n (1-based) of file, or "" if it can't be read.
func (l *lineReader) Line(file string, n int) string {
	if n < 1 || file == "" {
		return ""
	}
	lines, ok := l.cache[file]
	if !ok {
		out, err := git.Run(l.ctx, l.repo, "show", l.rev+file)
		if err == nil {
			lines = strings.Split(out, "\n")
		}
		l.cache[file] = lines
	}
	if n > len(lines) {
		return ""
	}
	return lines[n-1]
}

// Dismissed lists the user's dismissed findings, or clears them.
func (a *App) Dismissed(ctx context.Context, clear bool) int {
	store, err := a.dismissals(ctx)
	if err != nil {
		a.UI.Error("%v", err)
		return ExitError
	}
	if clear {
		n := len(store.Entries)
		store.Entries = nil
		if err := store.Save(); err != nil {
			a.UI.Error("%v", err)
			return ExitError
		}
		a.UI.Success("Forgot %d dismissed finding(s).", n)
		return ExitOK
	}
	if len(store.Entries) == 0 {
		a.UI.Info("No dismissed findings. Dismiss one with [d] when a push is blocked.")
		return ExitOK
	}
	for _, e := range store.Entries {
		a.UI.Printf("  %s  %s  %s", e.At.Local().Format("2006-01-02"), e.File, e.Title)
		if e.Code != "" {
			a.UI.Info("              %s", e.Code)
		}
	}
	a.UI.Info("\n  Stored in %s. Forget them with: prscout dismissed --clear", relPath(a.Repo, store.Path()))
	return ExitOK
}

// addsIgnoreMarker reports whether a diff adds a prscout:ignore comment.
func addsIgnoreMarker(diff string) bool {
	for _, l := range strings.Split(diff, "\n") {
		if strings.HasPrefix(l, "+") && !strings.HasPrefix(l, "+++") && strings.Contains(l, secrets.IgnoreMarker) {
			return true
		}
	}
	return false
}
