package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tylerlangties/pr-scout/internal/config"
	"github.com/tylerlangties/pr-scout/internal/ui"
)

// setup creates a repo with a main commit and a feature commit, and puts a
// fake claude on PATH that answers with result.
func setup(t *testing.T, result string) (repo string) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	// The fake records each prompt. In fix mode (acceptEdits) it edits a.go
	// like Claude would; otherwise it returns the canned review.
	script := `#!/bin/sh
cat > "` + dir + `/prompt.txt"
case "$*" in
  *acceptEdits*) echo "// fixed" >> a.go; printf '%s\n' '{"is_error":false,"result":"1. fixed: added guard"}' ;;
  *) printf '%s\n' '{"is_error":false,"structured_output":` + result + `}' ;;
esac
`
	os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o755)
	writeFakeCopilot(t, dir, bin, result)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CI", "")

	repo = filepath.Join(dir, "repo")
	os.MkdirAll(repo, 0o755)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n"), 0o644)
	git("add", ".")
	git("commit", "-qm", "init")
	git("checkout", "-qb", "feature")
	os.WriteFile(filepath.Join(repo, "a.go"), []byte("package a\n\nvar X = 1\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "go.sum"), []byte("ignored\n"), 0o644)
	git("add", ".")
	git("commit", "-qm", "add X")
	return repo
}

const twoFindings = `{"summary":"s","findings":[{"severity":"high","file":"a.go","line":3,"title":"bad","detail":"d"},{"severity":"low","file":"a.go","line":1,"title":"meh","detail":"d"}]}`

func newApp(t *testing.T, repo string, mut func(*config.Config)) *App {
	cfg := config.Default()
	cfg.Notify = false
	if mut != nil {
		mut(cfg)
	}
	return &App{Repo: repo, Cfg: cfg, UI: ui.New(), Manual: true}
}

func TestReviewJSON(t *testing.T) {
	repo := setup(t, twoFindings)
	a := newApp(t, repo, func(c *config.Config) { c.FailOn = "high" })
	var buf bytes.Buffer
	a.JSON = &buf

	tgt, err := a.ManualTarget(context.Background(), "main", "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if code := a.Review(context.Background(), tgt); code != ExitBlocked {
		t.Errorf("exit = %d, want %d", code, ExitBlocked)
	}
	var out Outcome
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", buf.String(), err)
	}
	if out.Status != "blocked" || out.Blocking != 1 || len(out.Findings) != 2 || out.Commits != 1 {
		t.Errorf("unexpected outcome: %+v", out)
	}
	if len(out.Files) != 1 || out.Files[0] != "a.go" {
		t.Errorf("go.sum should be ignored, files = %v", out.Files)
	}
	if out.Provider != "claude-code" || out.Against != "main" {
		t.Errorf("provider/against = %q/%q", out.Provider, out.Against)
	}
}

func TestReviewJSONError(t *testing.T) {
	repo := setup(t, twoFindings)
	a := newApp(t, repo, func(c *config.Config) { c.Provider = "ollama" }) // no model set
	var buf bytes.Buffer
	a.JSON = &buf
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, false)
	if code := a.Review(context.Background(), tgt); code != ExitError {
		t.Errorf("exit = %d, want %d", code, ExitError)
	}
	var out Outcome
	json.Unmarshal(buf.Bytes(), &out)
	if out.Status != "error" || !strings.Contains(out.Error, "set a model") {
		t.Errorf("unexpected outcome: %+v", out)
	}
}

func TestNotify(t *testing.T) {
	repo := setup(t, twoFindings)
	var got []string
	orig := notifySend
	t.Cleanup(func() { notifySend = orig })
	notifySend = func(title, body string) error { got = append(got, title+" | "+body); return nil }

	a := newApp(t, repo, func(c *config.Config) {
		c.Notify = true
		c.NotifyAfter = config.Duration{Duration: 0}
		c.FailOn = "high"
	})
	a.Manual = false // as in the hook
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, false)
	a.Review(context.Background(), tgt)
	if len(got) != 1 || !strings.Contains(got[0], "1 high · 0 medium · 1 low · push blocked") {
		t.Errorf("notifications = %q", got)
	}

	// Fast reviews stay quiet.
	got = nil
	a.Cfg.NotifyAfter = config.Duration{Duration: time.Hour}
	a.Review(context.Background(), tgt)
	if len(got) != 0 {
		t.Errorf("fast review notified: %q", got)
	}
}

func commit(t *testing.T, repo, name, content string) {
	t.Helper()
	os.WriteFile(filepath.Join(repo, name), []byte(content), 0o644)
	for _, args := range [][]string{{"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "commit", "-qm", "c"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func lastPrompt(t *testing.T, repo string) string {
	data, err := os.ReadFile(filepath.Join(filepath.Dir(repo), "prompt.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func runJSON(t *testing.T, a *App, pr bool) (int, Outcome) {
	t.Helper()
	var buf bytes.Buffer
	a.JSON = &buf
	tgt, err := a.ManualTarget(context.Background(), "main", "", false, pr)
	if err != nil {
		t.Fatal(err)
	}
	code := a.Review(context.Background(), tgt)
	var out Outcome
	if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON %q: %v", buf.String(), err)
	}
	return code, out
}

const noFindings = `{"summary":"fine","findings":[]}`

func TestSecretsBlockAndAreMasked(t *testing.T) {
	repo := setup(t, noFindings)
	key := "AKIA" + "IOSFODNN7" + "EXAMPLE"
	commit(t, repo, "cfg.go", "package a\n\nvar awsKey = \""+key+"\"\n")

	code, out := runJSON(t, newApp(t, repo, nil), false) // fail_on: none
	if code != ExitBlocked || out.Blocking != 1 || out.Findings[0].Source != "secret-scan" || out.Findings[0].Line != 3 {
		t.Errorf("secret should block even with fail_on none: code=%d %+v", code, out)
	}
	if p := lastPrompt(t, repo); strings.Contains(p, key) || !strings.Contains(p, "[REDACTED:AWS access key]") {
		t.Error("secret was sent to the model unmasked")
	}

	code, _ = runJSON(t, newApp(t, repo, func(c *config.Config) { c.Secrets = "warn" }), false)
	if code != ExitOK {
		t.Errorf("secrets: warn should not block, got %d", code)
	}
}

func TestIgnoreMarkerHidesModelFinding(t *testing.T) {
	repo := setup(t, twoFindings) // high finding on a.go:3
	commit(t, repo, "a.go", "package a\n\nvar X = 1 // prscout:ignore\n")
	code, out := runJSON(t, newApp(t, repo, func(c *config.Config) { c.FailOn = "high" }), false)
	if code != ExitOK || out.Hidden != 1 || len(out.Findings) != 1 {
		t.Errorf("code=%d hidden=%d findings=%+v", code, out.Hidden, out.Findings)
	}
}

func TestInteractiveDismissThenPush(t *testing.T) {
	repo := setup(t, twoFindings)
	var screen bytes.Buffer
	a := newApp(t, repo, func(c *config.Config) { c.FailOn = "high" })
	a.Manual = false
	// Menu: dismiss, pick finding 1 (the high one); nothing blocks after that.
	a.UI = ui.NewWith(&screen, strings.NewReader("d\n1\n"))
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, false)
	if code := a.Review(context.Background(), tgt); code != ExitOK {
		t.Fatalf("exit %d, screen:\n%s", code, screen.String())
	}

	// The dismissal sticks: pushing again reuses the cached review and
	// still hides the finding.
	code, out := runJSON(t, newApp(t, repo, func(c *config.Config) { c.FailOn = "high" }), false)
	if code != ExitOK || out.Hidden != 1 || !out.Cached {
		t.Errorf("dismissal not remembered on a cached review: code=%d %+v", code, out)
	}
	// A fresh review hides it too, and the model is told about it.
	a = newApp(t, repo, func(c *config.Config) { c.FailOn = "high" })
	a.NoCache = true
	code, out = runJSON(t, a, false)
	if code != ExitOK || out.Hidden != 1 || out.Cached {
		t.Errorf("dismissal not remembered: code=%d %+v", code, out)
	}
	if !strings.Contains(lastPrompt(t, repo), "Previously dismissed") {
		t.Error("prompt does not mention the dismissal")
	}
}

func TestInteractiveAbortAndPushAnyway(t *testing.T) {
	repo := setup(t, twoFindings)
	for input, want := range map[string]int{"\n": ExitBlocked, "a\n": ExitBlocked, "p\n": ExitOK, "zzz\np\n": ExitOK} {
		a := newApp(t, repo, func(c *config.Config) { c.FailOn = "high" })
		a.Manual = false
		a.UI = ui.NewWith(&bytes.Buffer{}, strings.NewReader(input))
		tgt, _ := a.ManualTarget(context.Background(), "main", "", false, false)
		if code := a.Review(context.Background(), tgt); code != want {
			t.Errorf("input %q: exit %d, want %d", input, code, want)
		}
	}
}

func TestInteractiveFix(t *testing.T) {
	repo := setup(t, twoFindings)
	var screen bytes.Buffer
	a := newApp(t, repo, func(c *config.Config) { c.FailOn = "high" })
	a.Manual = false
	a.UI = ui.NewWith(&screen, strings.NewReader("f\n"))
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, false)
	if code := a.Review(context.Background(), tgt); code != ExitBlocked {
		t.Errorf("fix should stop the push for review, got %d", code)
	}
	if p := lastPrompt(t, repo); !strings.Contains(p, "Never add \"prscout:ignore\"") {
		t.Error("fix prompt does not forbid silencing the review")
	}
	data, _ := os.ReadFile(filepath.Join(repo, "a.go"))
	if !strings.Contains(string(data), "// fixed") {
		t.Error("fix did not edit the working tree")
	}
	if p := lastPrompt(t, repo); !strings.Contains(p, "a.go:3 bad") {
		t.Errorf("fix prompt missing the finding:\n%s", p)
	}
	if !strings.Contains(screen.String(), "1. fixed") || !strings.Contains(screen.String(), "a.go") {
		t.Errorf("screen:\n%s", screen.String())
	}
}

func TestPRDraft(t *testing.T) {
	withPR := `{"summary":"s","findings":[],"pr":{"title":"Add X","body":"Adds X.\n\n## Changes\n- X"}}`
	repo := setup(t, withPR)
	var screen bytes.Buffer
	a := newApp(t, repo, nil)
	a.UI = ui.NewWith(&screen, nil)
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, true)
	if code := a.Review(context.Background(), tgt); code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(lastPrompt(t, repo), "Pull request description") {
		t.Error("prompt did not ask for a PR description")
	}
	body, err := os.ReadFile(filepath.Join(repo, ".git", "prscout", "pr-feature.md"))
	if err != nil || !strings.Contains(string(body), "## Changes") {
		t.Errorf("PR body not saved: %v %q", err, body)
	}
	if !strings.Contains(screen.String(), "gh pr create --title 'Add X' --body-file .git/prscout/pr-feature.md") {
		t.Errorf("screen:\n%s", screen.String())
	}
}

func TestParsePicks(t *testing.T) {
	if got, err := parsePicks("1, #3", 3); err != nil || len(got) != 2 || got[1] != 2 {
		t.Errorf("got %v %v", got, err)
	}
	if got, _ := parsePicks("all", 2); len(got) != 2 {
		t.Errorf("all: %v", got)
	}
	for _, bad := range []string{"", "0", "4", "x"} {
		if _, err := parsePicks(bad, 3); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAddsIgnoreMarker(t *testing.T) {
	if !addsIgnoreMarker("+++ b/a.go\n+x := 1 // prscout:ignore\n") {
		t.Error("missed added marker")
	}
	if addsIgnoreMarker("-x := 1 // prscout:ignore\n+x := 2\n") {
		t.Error("removed marker counted as added")
	}
}

func TestPRDraftHiddenWhenPushBlocked(t *testing.T) {
	withPR := `{"summary":"s","findings":[{"severity":"high","file":"a.go","line":3,"title":"bad","detail":"d"}],"pr":{"title":"Add X","body":"b"}}`
	repo := setup(t, withPR)
	var screen bytes.Buffer
	a := newApp(t, repo, func(c *config.Config) { c.FailOn = "high" })
	a.Manual = false
	a.UI = ui.NewWith(&screen, nil)
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, true)
	if code := a.Review(context.Background(), tgt); code != ExitBlocked {
		t.Fatalf("exit %d", code)
	}
	if strings.Contains(screen.String(), "Pull request draft") {
		t.Error("PR draft shown for a blocked push")
	}
}

// writeFakeCopilot installs a fake copilot CLI that replays a JSONL event
// stream: the review result, or (with --allow-tool=write) an edit to a.go.
func writeFakeCopilot(t *testing.T, dir, bin, result string) {
	t.Helper()
	stream := func(answer string) string {
		msg, _ := json.Marshal(map[string]any{"type": "assistant.message", "data": map[string]any{
			"content": answer, "phase": "final_answer", "model": "fake-model", "outputTokens": 10}})
		return string(msg) + "\n" + `{"type":"result","exitCode":0,"usage":{"premiumRequests":1}}` + "\n"
	}
	os.WriteFile(filepath.Join(dir, "copilot-review.jsonl"), []byte(stream("```json\n"+result+"\n```")), 0o644)
	os.WriteFile(filepath.Join(dir, "copilot-fix.jsonl"), []byte(stream("1. fixed: added guard")), 0o644)
	script := `#!/bin/sh
cat > "` + dir + `/prompt.txt"
echo "$*" > "` + dir + `/copilot-args.txt"
case "$*" in
  *--allow-tool=write*) echo "// fixed by copilot" >> a.go; cat "` + dir + `/copilot-fix.jsonl" ;;
  *) cat "` + dir + `/copilot-review.jsonl" ;;
esac
`
	os.WriteFile(filepath.Join(bin, "copilot"), []byte(script), 0o755)
}

func TestCopilotReviewAndFix(t *testing.T) {
	repo := setup(t, twoFindings)
	var screen bytes.Buffer
	a := newApp(t, repo, func(c *config.Config) { c.Provider = "copilot"; c.FailOn = "high" })
	a.Manual = false
	a.UI = ui.NewWith(&screen, strings.NewReader("f\n"))
	tgt, _ := a.ManualTarget(context.Background(), "main", "", false, false)
	if code := a.Review(context.Background(), tgt); code != ExitBlocked {
		t.Fatalf("exit %d, screen:\n%s", code, screen.String())
	}
	out := screen.String()
	for _, want := range []string{"· copilot", "fake-model · 1 premium request", "[f]ix with Copilot", "Copilot finished", "1. fixed: added guard"} {
		if !strings.Contains(out, want) {
			t.Errorf("screen missing %q:\n%s", want, out)
		}
	}
	data, _ := os.ReadFile(filepath.Join(repo, "a.go"))
	if !strings.Contains(string(data), "fixed by copilot") {
		t.Error("copilot fix did not edit the working tree")
	}
	args, _ := os.ReadFile(filepath.Join(filepath.Dir(repo), "copilot-args.txt"))
	if !strings.Contains(string(args), "--deny-tool=shell") {
		t.Errorf("fix run must deny shell: %s", args)
	}
	if p := lastPrompt(t, repo); !strings.Contains(p, "a.go:3 bad") {
		t.Errorf("fix prompt missing finding")
	}
}

func TestPickFixer(t *testing.T) {
	setup(t, noFindings) // puts fake claude and copilot on PATH
	cases := []struct{ provider, fix, want string }{
		{"claude-code", "auto", "claude-code"},
		{"copilot", "auto", "copilot"},
		{"ollama", "auto", "claude-code"},
		{"claude-code", "copilot", "copilot"},
	}
	for _, c := range cases {
		a := newApp(t, "", func(cfg *config.Config) { cfg.Provider, cfg.Fix = c.provider, c.fix })
		f, err := a.pickFixer()
		if err != nil || f.kind != c.want {
			t.Errorf("provider=%s fix=%s: got %+v %v, want %s", c.provider, c.fix, f, err, c.want)
		}
	}
	a := newApp(t, "", func(cfg *config.Config) { cfg.Fix = "off" })
	if _, err := a.pickFixer(); err == nil {
		t.Error("fix: off should disable fixing")
	}
}
