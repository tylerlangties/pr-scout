// Package app runs reviews: it resolves what to review, calls the provider
// and decides whether a push may continue.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tylerlangties/pr-scout/internal/cache"
	"github.com/tylerlangties/pr-scout/internal/config"
	"github.com/tylerlangties/pr-scout/internal/dismiss"
	"github.com/tylerlangties/pr-scout/internal/git"
	"github.com/tylerlangties/pr-scout/internal/notify"
	"github.com/tylerlangties/pr-scout/internal/provider"
	"github.com/tylerlangties/pr-scout/internal/review"
	"github.com/tylerlangties/pr-scout/internal/secrets"
	"github.com/tylerlangties/pr-scout/internal/ui"
)

// Exit codes. A non-zero exit from the pre-push hook aborts the push.
const (
	ExitOK      = 0
	ExitBlocked = 1
	ExitError   = 2
)

// App holds what every command needs.
type App struct {
	Repo     string
	Cfg      *config.Config
	UI       *ui.UI
	Provider string // overrides Cfg.Provider when set
	// Manual is true for `prscout review`: failures exit non-zero instead
	// of applying the push-time on_error policy.
	Manual bool
	// JSON, when set, receives the outcome as JSON instead of the
	// human-readable report.
	JSON io.Writer
	// NoCache forces a fresh review even if this diff was reviewed before.
	NoCache bool
}

// Target is one range to review plus how to describe it.
type Target struct {
	Range   git.Range
	Against string // e.g. "origin/main", shown in the header
	// Branch is the local branch being reviewed, for the PR draft.
	Branch string
	// PRBase is the branch a pull request would target, e.g. "main".
	PRBase string
	// WantPR asks for a pull request draft along with the review.
	WantPR bool
}

// Outcome is the result of one review, as printed by --json.
type Outcome struct {
	// Status is "pass", "blocked", "error" or "skipped" (nothing to review).
	Status    string           `json:"status"`
	Provider  string           `json:"provider,omitempty"`
	Against   string           `json:"against,omitempty"`
	Base      string           `json:"base,omitempty"`
	Head      string           `json:"head,omitempty"`
	Staged    bool             `json:"staged,omitempty"`
	Commits   int              `json:"commits"`
	Files     []string         `json:"files"`
	Dropped   []string         `json:"dropped_files,omitempty"`
	FailOn    string           `json:"fail_on"`
	ElapsedMS int64            `json:"elapsed_ms"`
	Summary   string           `json:"summary,omitempty"`
	Findings  []review.Finding `json:"findings"`
	Blocking  int              `json:"blocking"`
	// Hidden counts model findings dropped because they were dismissed
	// before or sit on a line marked prscout:ignore.
	Hidden int           `json:"hidden"`
	PR     *review.PR    `json:"pr,omitempty"`
	Usage  *review.Usage `json:"usage,omitempty"`
	// Cached is true when the review was reused from an earlier run on the
	// same diff; CachedAt is when that review ran. Usage is then empty,
	// since nothing was spent.
	Cached   bool       `json:"cached"`
	CachedAt *time.Time `json:"cached_at,omitempty"`
	Error    string     `json:"error,omitempty"`
}

// Review reviews t and returns an exit code.
func (a *App) Review(ctx context.Context, t Target) int {
	out := &Outcome{
		Against: t.Against, Base: t.Range.Base, Head: t.Range.Head, Staged: t.Range.Staged,
		FailOn: a.Cfg.FailOn, Files: []string{}, Findings: []review.Finding{},
	}
	code := a.review(ctx, t, out)
	if a.JSON != nil {
		enc := json.NewEncoder(a.JSON)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			a.UI.Error("writing JSON: %v", err)
		}
	}
	return code
}

func (a *App) review(ctx context.Context, t Target, out *Outcome) int {
	cfg := a.Cfg
	fail := func(err error) int {
		out.Status, out.Error = "error", err.Error()
		a.UI.Error("%v", err)
		return a.onError()
	}

	name := cfg.Provider
	if a.Provider != "" {
		name = a.Provider
	}
	out.Provider = name
	pcfg, ok := cfg.Providers[name]
	if !ok {
		return fail(fmt.Errorf("provider %q is not defined", name))
	}

	files, err := git.ChangedFiles(ctx, a.Repo, t.Range)
	if err != nil {
		return fail(err)
	}
	ignore := git.NewMatcher(cfg.Ignore)
	added, deleted := 0, 0
	for _, f := range files {
		if f.Binary || ignore.Match(f.Path) {
			continue
		}
		out.Files = append(out.Files, f.Path)
		added += f.Added
		deleted += f.Deleted
	}
	if len(out.Files) == 0 {
		out.Status = "skipped"
		a.UI.Info("pr-scout: no reviewable changes%s", againstSuffix(t))
		return ExitOK
	}

	raw, err := git.Diff(ctx, a.Repo, t.Range, out.Files)
	if err != nil {
		return fail(err)
	}

	// Look for credentials before anything leaves the machine, and mask them.
	var secretFindings []review.Finding
	if cfg.Secrets != "off" {
		hits := secrets.Scan(raw)
		raw = secrets.Redact(raw, hits)
		for _, h := range hits {
			secretFindings = append(secretFindings, secretFinding(h))
		}
	}

	diff, dropped := git.Truncate(git.Annotate(raw), cfg.MaxDiffBytes)
	out.Dropped = dropped
	commits, err := git.CommitSubjects(ctx, a.Repo, t.Range)
	if err != nil {
		return fail(err)
	}
	out.Commits = len(commits)

	store, err := a.dismissals(ctx)
	if err != nil {
		a.UI.Warn("could not read dismissed findings: %v", err)
	}

	p, err := provider.New(name, pcfg, a.Repo)
	if err != nil {
		return fail(err)
	}

	a.UI.Header(describe(len(commits), t.Range.Staged, len(out.Files), added, deleted)+againstSuffix(t), p.Describe())
	if len(dropped) > 0 {
		a.UI.Warn("diff is over %d bytes; %d file(s) left out of the review", cfg.MaxDiffBytes, len(dropped))
	}
	if len(secretFindings) > 0 {
		a.UI.Warn("%d possible secret(s) found; masked before sending the diff to %s", len(secretFindings), name)
	}

	var hints []string
	if store != nil {
		hints = store.Hints(out.Files)
	}
	input := review.Input{
		Diff:         diff,
		Commits:      commits,
		Rules:        cfg.Rules,
		DroppedFiles: dropped,
		JSONInPrompt: p.WantsSchemaInPrompt(),
		Dismissed:    hints,
		WantPR:       t.WantPR,
		Redacted:     len(secretFindings) > 0,
	}
	req := review.Request{Prompt: review.Build(input), Schema: review.SchemaFor(t.WantPR)}

	rc, key := a.openCache(ctx, pcfg, input, req.Schema)
	var hit *cache.Entry
	if rc != nil {
		hit, _ = rc.Get(key)
	}

	start := time.Now()
	var res *review.Result
	if hit != nil {
		res = hit.Result
		out.Cached, out.CachedAt = true, &hit.At
		if a.JSON == nil {
			a.cacheHitMessage(hit)
		}
		res.Usage = nil // this run spent nothing
	} else {
		rctx, cancel := context.WithTimeout(ctx, cfg.Timeout.Duration)
		defer cancel()
		stop := func() {}
		if a.JSON == nil {
			stop = a.UI.Spin("Reviewing")
		}
		res, err = p.Review(rctx, req)
		stop()
		if err == nil && rc != nil {
			// Store the raw result: dismissals and ignore markers are
			// applied below on every run, cached or not.
			if perr := rc.Put(key, name, res); perr != nil {
				a.UI.Warn("could not cache the review: %v", perr)
			}
		}
	}
	elapsed := time.Since(start)
	out.ElapsedMS = elapsed.Milliseconds()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("review timed out after %s (raise timeout in .prscout.yml)", cfg.Timeout.Duration)
		} else {
			err = fmt.Errorf("review failed: %w", err)
		}
		a.notify(elapsed, "Review failed", err.Error())
		// The secret scan ran locally, so its result stands even when the
		// model is unavailable.
		if len(secretFindings) == 0 {
			return fail(err)
		}
		out.Error = err.Error()
		a.UI.Error("%v", err)
		res = &review.Result{Summary: "The model review failed; showing local checks only."}
	}

	lines := newLineReader(ctx, a.Repo, t.Range)
	res.Findings, out.Hidden = a.filter(res.Findings, store, lines)
	res.Findings = append(secretFindings, res.Findings...)
	res.Sort()

	out.Summary, out.Findings, out.PR, out.Usage = res.Summary, res.Findings, res.PR, res.Usage
	blocking := a.blocking(res.Findings)
	out.Blocking = len(blocking)
	switch {
	case len(blocking) > 0:
		out.Status = "blocked"
	case out.Error != "":
		out.Status = "error"
	default:
		out.Status = "pass"
	}
	a.notify(elapsed, notifyTitle(out), notifyBody(res, len(blocking), a.Manual, elapsed))

	if a.JSON != nil {
		if len(blocking) > 0 {
			return ExitBlocked
		}
		return ExitOK
	}

	a.UI.Report(res, elapsed)
	if out.Hidden > 0 {
		a.UI.Info("  %d finding(s) hidden (dismissed before or marked prscout:ignore)", out.Hidden)
	}
	code := ExitOK
	if len(blocking) > 0 {
		if cfg.Interactive && a.UI.Interactive() {
			code = a.interact(ctx, t, res, store, lines)
		} else {
			a.blockedMessage(len(blocking))
			code = ExitBlocked
		}
	}
	// A blocked push drafts the PR again next time, so only show the draft
	// once the push goes ahead (or always, for a manual review).
	if res.PR != nil && res.PR.Title != "" && (code == ExitOK || a.Manual) {
		a.showPR(ctx, t, res.PR)
	}
	return code
}

// blocking returns the findings that stop a push: secret-scan hits when
// secrets is "block", and model findings at or above fail_on.
func (a *App) blocking(findings []review.Finding) []review.Finding {
	var out []review.Finding
	min := review.Severity(a.Cfg.FailOn).Rank()
	for _, f := range findings {
		switch {
		case f.Source == secretSource:
			if a.Cfg.Secrets == "block" {
				out = append(out, f)
			}
		case a.Cfg.FailOn != "none" && f.Severity.Rank() >= min:
			out = append(out, f)
		}
	}
	return out
}

func (a *App) blockedMessage(n int) {
	if a.Manual {
		a.UI.Error("%d blocking finding(s).", n)
		return
	}
	a.UI.Error("%d blocking finding(s). Push aborted.", n)
	a.UI.Info("  Fix them, or push anyway with: git push --no-verify")
}

const secretSource = "secret-scan"

func secretFinding(h secrets.Hit) review.Finding {
	return review.Finding{
		Severity: review.High,
		File:     h.File,
		Line:     h.Line,
		Title:    "Possible " + h.Rule + " committed",
		Detail: "Pushing a credential exposes it to everyone with access to the repository, " +
			"and it stays in git history even after the line is removed. " +
			"It was masked before the diff was sent to the model.",
		Suggestion: "Load it from an environment variable or secret manager, and rotate it if it was pushed before. " +
			"If it is a test fixture or not a secret, add a prscout:ignore comment on or above the line.",
		Source: secretSource,
	}
}

// filter drops model findings that were dismissed before or sit on (or just
// below) a line containing prscout:ignore, and returns how many it dropped.
func (a *App) filter(findings []review.Finding, store *dismiss.Store, lines *lineReader) ([]review.Finding, int) {
	var kept []review.Finding
	hidden := 0
	for _, f := range findings {
		code := lines.Line(f.File, f.Line)
		above := lines.Line(f.File, f.Line-1)
		if strings.Contains(code, secrets.IgnoreMarker) || strings.Contains(above, secrets.IgnoreMarker) ||
			(store != nil && store.Matches(f.File, code)) {
			hidden++
			continue
		}
		kept = append(kept, f)
	}
	return kept, hidden
}

// dismissals loads the user's dismissed findings from the git directory.
func (a *App) dismissals(ctx context.Context) (*dismiss.Store, error) {
	p, err := git.Run(ctx, a.Repo, "rev-parse", "--git-path", "prscout/dismissed.json")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(a.Repo, p)
	}
	return dismiss.Load(p)
}

// showPR prints the drafted pull request and saves the body for gh.
func (a *App) showPR(ctx context.Context, t Target, pr *review.PR) {
	saved, cmd := "", ""
	name := "pr-description.md"
	if t.Branch != "" {
		name = "pr-" + strings.NewReplacer("/", "-", "\\", "-").Replace(t.Branch) + ".md"
	}
	if p, err := git.Run(ctx, a.Repo, "rev-parse", "--git-path", "prscout/"+name); err == nil {
		if !filepath.IsAbs(p) {
			p = filepath.Join(a.Repo, p)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
			if err := os.WriteFile(p, []byte(strings.TrimSpace(pr.Body)+"\n"), 0o644); err == nil {
				saved = relPath(a.Repo, p)
				cmd = "gh pr create --title " + shellQuote(pr.Title) + " --body-file " + shellQuote(saved)
				if t.PRBase != "" {
					cmd += " --base " + shellQuote(t.PRBase)
				}
			}
		}
	}
	a.UI.PR(pr.Title, pr.Body, saved, cmd)
}

func relPath(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return r
	}
	return p
}

// shellQuote quotes s for POSIX shells.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// notify sends a desktop notification for reviews slow enough that the
// user may have looked away. Failures are ignored: it's a convenience.
func (a *App) notify(elapsed time.Duration, title, body string) {
	if !a.Cfg.Notify || a.JSON != nil || os.Getenv("CI") != "" || elapsed < a.Cfg.NotifyAfter.Duration {
		return
	}
	_ = notifySend(title, body)
}

// notifySend is a variable so tests can capture notifications.
var notifySend = notify.Send

func notifyTitle(out *Outcome) string {
	title := "pr-scout"
	if out.Against != "" {
		title += " · vs " + out.Against
	}
	return title
}

func notifyBody(res *review.Result, blocking int, manual bool, elapsed time.Duration) string {
	took := elapsed.Round(time.Second).String()
	if len(res.Findings) == 0 {
		return "✔ No issues found (" + took + ")"
	}
	counts := map[review.Severity]int{}
	for _, f := range res.Findings {
		counts[f.Severity]++
	}
	body := fmt.Sprintf("%d high · %d medium · %d low", counts[review.High], counts[review.Medium], counts[review.Low])
	switch {
	case blocking > 0 && !manual:
		body += " · push blocked"
	case !manual:
		body += " · pushing"
	}
	return body + " (" + took + ")"
}

// onError applies the on_error policy to a failed review.
func (a *App) onError() int {
	if a.Manual {
		return ExitError
	}
	if a.Cfg.OnError == "block" {
		a.UI.Info("  on_error is \"block\"; push aborted. Bypass with: git push --no-verify")
		return ExitError
	}
	a.UI.Info("  Continuing without a review (on_error: allow).")
	return ExitOK
}

func describe(commits int, staged bool, files, added, deleted int) string {
	what := "reviewing "
	switch {
	case staged:
		what += "staged changes, "
	case commits == 1:
		what += "1 commit, "
	case commits > 1:
		what += fmt.Sprintf("%d commits, ", commits)
	}
	plural := "s"
	if files == 1 {
		plural = ""
	}
	return what + fmt.Sprintf("%d file%s (+%d −%d)", files, plural, added, deleted)
}

func againstSuffix(t Target) string {
	if t.Against == "" {
		return ""
	}
	return " vs " + t.Against
}

// PrePush runs the hook: it reads git's ref updates from stdin and reviews
// each branch being pushed. remote is the hook's first argument.
func (a *App) PrePush(ctx context.Context, remote string, stdin io.Reader) int {
	if os.Getenv("PRSCOUT_SKIP") != "" {
		a.UI.Info("pr-scout: skipped (PRSCOUT_SKIP is set)")
		return ExitOK
	}

	// The pre-commit framework passes the range in variables instead of stdin.
	if from, to := os.Getenv("PRE_COMMIT_FROM_REF"), os.Getenv("PRE_COMMIT_TO_REF"); from != "" && to != "" {
		if r := os.Getenv("PRE_COMMIT_REMOTE_NAME"); r != "" {
			remote = r
		}
		ups := []git.PushUpdate{{LocalRef: to, LocalSHA: to, RemoteSHA: from}}
		return a.reviewUpdates(ctx, remote, ups)
	}

	ups, err := git.ParsePrePush(stdin)
	if err != nil {
		a.UI.Error("%v", err)
		return a.onError()
	}
	return a.reviewUpdates(ctx, remote, ups)
}

func (a *App) reviewUpdates(ctx context.Context, remote string, ups []git.PushUpdate) int {
	worst := ExitOK
	for _, u := range ups {
		if u.IsDelete() || strings.HasPrefix(u.LocalRef, "refs/tags/") {
			continue
		}
		t, err := a.pushTarget(ctx, remote, u)
		if err != nil {
			a.UI.Error("%v", err)
			worst = max(worst, a.onError())
			continue
		}
		if t.Range.Base == t.Range.Head {
			continue // nothing new
		}
		worst = max(worst, a.Review(ctx, t))
	}
	return worst
}

// pushTarget works out which commits a ref update sends.
func (a *App) pushTarget(ctx context.Context, remote string, u git.PushUpdate) (Target, error) {
	head := u.LocalSHA
	branch := strings.TrimPrefix(u.LocalRef, "refs/heads/")
	if !u.IsNewBranch() && git.HasCommit(ctx, a.Repo, u.RemoteSHA) {
		base, err := git.MergeBase(ctx, a.Repo, u.RemoteSHA, head)
		if err != nil {
			return Target{}, err
		}
		against := strings.TrimPrefix(u.RemoteRef, "refs/heads/")
		if remote != "" {
			against = remote + "/" + against
		}
		return Target{Range: git.Range{Base: base, Head: head}, Against: against, Branch: branch}, nil
	}
	// A new branch (or one whose remote tip we don't have): compare with the
	// default branch, which is what the pull request will be opened against.
	if remote == "" {
		remote = "origin"
	}
	ref, err := git.DefaultBranchRef(ctx, a.Repo, remote, a.Cfg.BaseBranch)
	if err != nil {
		return Target{}, err
	}
	base, err := git.MergeBase(ctx, a.Repo, ref, head)
	if err != nil {
		return Target{}, err
	}
	return Target{
		Range: git.Range{Base: base, Head: head}, Against: ref, Branch: branch,
		PRBase: strings.TrimPrefix(ref, remote+"/"),
		WantPR: a.Cfg.PRDescription,
	}, nil
}

// ManualTarget resolves the range for `prscout review`. With no base it uses
// the branch's upstream, falling back to the default branch. wantPR also
// drafts a pull request; it compares with the default branch, as a PR would.
func (a *App) ManualTarget(ctx context.Context, baseRef, head string, staged, wantPR bool) (Target, error) {
	if staged {
		return Target{Range: git.Range{Staged: true}, WantPR: wantPR}, nil
	}
	if head == "" {
		head = "HEAD"
	}
	if baseRef == "" && wantPR {
		if ref, err := git.DefaultBranchRef(ctx, a.Repo, "origin", a.Cfg.BaseBranch); err == nil {
			baseRef = ref
		}
	}
	if baseRef == "" {
		if up, err := git.Run(ctx, a.Repo, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
			baseRef = up
		} else if ref, err := git.DefaultBranchRef(ctx, a.Repo, "origin", a.Cfg.BaseBranch); err == nil {
			baseRef = ref
		} else {
			return Target{}, errors.New("no upstream or default branch found; pass --base <ref>")
		}
	}
	base, err := git.MergeBase(ctx, a.Repo, baseRef, head)
	if err != nil {
		return Target{}, err
	}
	headSHA, err := git.Run(ctx, a.Repo, "rev-parse", head)
	if err != nil {
		return Target{}, err
	}
	branch := ""
	if head == "HEAD" {
		branch, _ = git.Run(ctx, a.Repo, "rev-parse", "--abbrev-ref", "HEAD")
	}
	return Target{
		Range: git.Range{Base: base, Head: headSHA}, Against: baseRef, Branch: branch,
		PRBase: strings.TrimPrefix(baseRef, "origin/"), WantPR: wantPR,
	}, nil
}
