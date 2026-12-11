package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tylerlangties/pr-scout/internal/config"
)

// called reports whether the fake model ran since the last call, by
// checking for (and removing) the prompt it records.
func called(t *testing.T, repo string) bool {
	t.Helper()
	p := filepath.Join(filepath.Dir(repo), "prompt.txt")
	_, err := os.Stat(p)
	os.Remove(p)
	return err == nil
}

func TestCacheReusesReview(t *testing.T) {
	repo := setup(t, twoFindings)
	high := func(c *config.Config) { c.FailOn = "high" }

	code, out := runJSON(t, newApp(t, repo, high), false)
	if code != ExitBlocked || out.Cached || !called(t, repo) {
		t.Fatalf("first run: code=%d cached=%v", code, out.Cached)
	}
	code, out = runJSON(t, newApp(t, repo, high), false)
	if code != ExitBlocked || !out.Cached || out.CachedAt == nil || called(t, repo) {
		t.Fatalf("second run should reuse the review: code=%d %+v", code, out)
	}
	if len(out.Findings) != 2 || out.Usage != nil {
		t.Errorf("cached outcome: findings=%d usage=%+v", len(out.Findings), out.Usage)
	}

	// fail_on only decides what to do with the result: still a hit.
	code, out = runJSON(t, newApp(t, repo, func(c *config.Config) { c.FailOn = "none" }), false)
	if code != ExitOK || !out.Cached {
		t.Errorf("changing fail_on should not invalidate: code=%d cached=%v", code, out.Cached)
	}
}

func TestCacheMisses(t *testing.T) {
	repo := setup(t, twoFindings)
	runJSON(t, newApp(t, repo, nil), false)
	called(t, repo)

	cases := []struct {
		name string
		mut  func(*config.Config)
		app  func(*App)
		env  string
	}{
		{name: "model changed", mut: func(c *config.Config) {
			p := c.Providers["claude-code"]
			p.Model = "opus"
			c.Providers["claude-code"] = p
		}},
		{name: "rules changed", mut: func(c *config.Config) { c.Rules = "be strict" }},
		{name: "--no-cache", app: func(a *App) { a.NoCache = true }},
		{name: "PRSCOUT_NO_CACHE", env: "1"},
		{name: "cache: false", mut: func(c *config.Config) { c.Cache = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PRSCOUT_NO_CACHE", tc.env)
			a := newApp(t, repo, tc.mut)
			if tc.app != nil {
				tc.app(a)
			}
			if _, out := runJSON(t, a, false); out.Cached || !called(t, repo) {
				t.Errorf("expected a fresh review, cached=%v", out.Cached)
			}
		})
	}

	// A new commit changes the diff.
	commit(t, repo, "a.go", "package a\n\nvar X = 2\n")
	if _, out := runJSON(t, newApp(t, repo, nil), false); out.Cached || !called(t, repo) {
		t.Error("a changed diff reused the old review")
	}
}

func TestCacheSkipsFailedReviews(t *testing.T) {
	repo := setup(t, `"not a review"`)
	for i := 0; i < 2; i++ {
		code, out := runJSON(t, newApp(t, repo, nil), false)
		if code != ExitError || out.Cached {
			t.Fatalf("run %d: code=%d %+v", i, code, out)
		}
	}
	a := newApp(t, repo, nil)
	rc, err := a.reviewCache(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n, _, _ := rc.Stats(); n != 0 {
		t.Errorf("%d failed review(s) cached", n)
	}
}
