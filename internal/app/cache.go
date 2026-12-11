package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tylerlangties/pr-scout/internal/cache"
	"github.com/tylerlangties/pr-scout/internal/config"
	"github.com/tylerlangties/pr-scout/internal/git"
	"github.com/tylerlangties/pr-scout/internal/review"
)

// cacheEnabled reports whether reviews may be reused for this run.
func (a *App) cacheEnabled() bool {
	return a.Cfg.Cache && !a.NoCache && os.Getenv("PRSCOUT_NO_CACHE") == ""
}

// reviewCache opens the cache in the repository's common git directory, so
// linked worktrees share it.
func (a *App) reviewCache(ctx context.Context) (*cache.Cache, error) {
	dir, err := git.Run(ctx, a.Repo, "rev-parse", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(a.Repo, dir)
	}
	return cache.New(filepath.Join(dir, "prscout", "cache"), a.Cfg.CacheTTL.Duration), nil
}

// openCache returns the cache and the key for this review, or nil when
// caching is off or unavailable.
//
// The key covers what shapes the model's answer: the provider's settings and
// the prompt, which holds the diff, rules, commit messages and output format.
// Dismissals are left out of it on purpose: they are applied to every result,
// cached or not, so dismissing a finding and pushing again is a cache hit.
func (a *App) openCache(ctx context.Context, p config.Provider, in review.Input, schema string) (*cache.Cache, string) {
	if !a.cacheEnabled() {
		return nil, ""
	}
	rc, err := a.reviewCache(ctx)
	if err != nil {
		a.UI.Warn("review cache unavailable: %v", err)
		return nil, ""
	}
	in.Dismissed = nil
	key := cache.Key(p.Type, p.Model, p.BaseURL, strconv.FormatBool(p.Agentic), strconv.Itoa(p.MaxTokens),
		review.Build(in), schema)
	return rc, key
}

// cacheHitMessage says a review was reused, by whom and how to get a fresh
// one. The model may have missed something, so this is never silent.
func (a *App) cacheHitMessage(e *cache.Entry) {
	detail := "same diff"
	if u := e.Result.Usage; u != nil {
		if u.Model != "" {
			detail = u.Model + " · " + detail
		}
		if u.PremiumRequests > 0 {
			detail += ", saved " + plural(u.PremiumRequests, "premium request")
		}
	}
	a.UI.Info("♻ Reusing the review from %s (%s)", ago(e.At), detail)
	if a.Manual {
		a.UI.Info("  For a fresh review: prscout review --no-cache")
	} else {
		a.UI.Info("  For a fresh review: PRSCOUT_NO_CACHE=1 git push")
	}
}

func plural(n float64, word string) string {
	s := strconv.FormatFloat(n, 'f', -1, 64) + " " + word
	if n != 1 {
		s += "s"
	}
	return s
}

// ago formats how long ago t was, e.g. "just now", "12m ago", "3h ago".
func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// shortDuration drops zero units from a duration: "24h", not "24h0m0s".
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// Cache shows how many reviews are cached, or clears them.
func (a *App) Cache(ctx context.Context, clear bool) int {
	rc, err := a.reviewCache(ctx)
	if err != nil {
		a.UI.Error("%v", err)
		return ExitError
	}
	if clear {
		n, err := rc.Clear()
		if err != nil {
			a.UI.Error("%v", err)
			return ExitError
		}
		a.UI.Success("Removed %d cached review(s).", n)
		return ExitOK
	}
	n, size, err := rc.Stats()
	if err != nil {
		a.UI.Error("%v", err)
		return ExitError
	}
	state := "on, entries kept for " + shortDuration(a.Cfg.CacheTTL.Duration)
	if !a.Cfg.Cache {
		state = "off (cache: false)"
	}
	a.UI.Printf("  %d cached review(s), %.1f KB · caching is %s", n, float64(size)/1024, state)
	a.UI.Info("  Stored in %s. Clear with: prscout cache --clear", relPath(a.Repo, rc.Dir()))
	return ExitOK
}
