// Command prscout reviews your branch with an LLM before you push it.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/tylerlangties/pr-scout/internal/app"
	"github.com/tylerlangties/pr-scout/internal/config"
	"github.com/tylerlangties/pr-scout/internal/git"
	"github.com/tylerlangties/pr-scout/internal/hook"
	"github.com/tylerlangties/pr-scout/internal/ui"
)

// version is set at build time by GoReleaser.
var version = "dev"

const usage = `prscout: an LLM code review that runs before you push.

Usage:
  prscout install [--force]   Install the pre-push hook in this repo
  prscout uninstall           Remove the pre-push hook
  prscout init                Write a starter .prscout.yml
  prscout review [flags]      Review the current branch now
  prscout dismissed [--clear] List (or forget) findings you marked as not an issue
  prscout cache [--clear]     Show (or clear) cached reviews
  prscout version

Review flags:
  --base <ref>       Compare against this ref (default: upstream, then origin's default branch)
  --head <ref>       Last commit to review (default: HEAD)
  --staged           Review staged changes instead of commits
  --pr               Also draft a pull request title and description
  --provider <name>  Use this provider instead of the configured one
  --no-cache         Review again even if this diff was reviewed before
  --json             Print the result as JSON on stdout (for CI and scripts).
                     Exit status: 0 pass, 1 blocked by fail_on, 2 error

Environment:
  PRSCOUT_PROVIDER=<name>   Pick the provider for one run
  PRSCOUT_SKIP=1            Skip the review for one push
  PRSCOUT_NO_CACHE=1        Don't reuse a cached review for this push
`

func main() {
	os.Exit(run())
}

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	u := ui.New()

	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		return app.ExitError
	}
	cmd, args := os.Args[1], os.Args[2:]

	switch cmd {
	case "version", "--version", "-v":
		fmt.Println("prscout", version)
		return app.ExitOK
	case "help", "--help", "-h":
		fmt.Print(usage)
		return app.ExitOK
	}

	wd, _ := os.Getwd()
	repo, err := git.RepoRoot(ctx, wd)
	if err != nil {
		u.Error("not inside a git repository")
		// Never break a push because of our own setup problem.
		if cmd == "hook" {
			return app.ExitOK
		}
		return app.ExitError
	}

	switch cmd {
	case "install":
		fs := flag.NewFlagSet("install", flag.ContinueOnError)
		force := fs.Bool("force", false, "replace an existing pre-push hook (kept as pre-push.backup)")
		if fs.Parse(args) != nil {
			return app.ExitError
		}
		p, err := hook.Install(ctx, repo, *force)
		if err != nil {
			u.Error("%v", err)
			return app.ExitError
		}
		u.Printf("✔ Installed pre-push hook at %s", rel(repo, p))
		u.Info("  Your next git push will be reviewed. Skip once with: PRSCOUT_SKIP=1 git push")
		return app.ExitOK

	case "uninstall":
		p, err := hook.Uninstall(ctx, repo)
		if err != nil {
			u.Error("%v", err)
			return app.ExitError
		}
		u.Printf("✔ Removed pre-push hook at %s", rel(repo, p))
		return app.ExitOK

	case "init":
		p := filepath.Join(repo, config.RepoFile)
		if _, err := os.Stat(p); err == nil {
			u.Error("%s already exists", config.RepoFile)
			return app.ExitError
		}
		if err := os.WriteFile(p, []byte(config.Sample), 0o644); err != nil {
			u.Error("%v", err)
			return app.ExitError
		}
		u.Printf("✔ Wrote %s", config.RepoFile)
		u.Info("  Next: prscout install")
		return app.ExitOK
	}

	cfg, err := config.Load(repo)
	if err != nil {
		u.Error("config: %v", err)
		if cmd == "hook" {
			return app.ExitOK
		}
		return app.ExitError
	}
	a := &app.App{Repo: repo, Cfg: cfg, UI: u}

	switch cmd {
	case "hook":
		if len(args) == 0 || args[0] != "pre-push" {
			u.Error("usage: prscout hook pre-push <remote> <url>")
			return app.ExitError
		}
		remote := ""
		if len(args) > 1 {
			remote = args[1]
		}
		return a.PrePush(ctx, remote, os.Stdin)

	case "dismissed":
		fs := flag.NewFlagSet("dismissed", flag.ContinueOnError)
		clear := fs.Bool("clear", false, "forget all dismissed findings")
		if fs.Parse(args) != nil {
			return app.ExitError
		}
		return a.Dismissed(ctx, *clear)

	case "cache":
		fs := flag.NewFlagSet("cache", flag.ContinueOnError)
		clear := fs.Bool("clear", false, "remove all cached reviews")
		if fs.Parse(args) != nil {
			return app.ExitError
		}
		return a.Cache(ctx, *clear)

	case "review":
		fs := flag.NewFlagSet("review", flag.ContinueOnError)
		base := fs.String("base", "", "ref to compare against")
		head := fs.String("head", "", "last commit to review")
		staged := fs.Bool("staged", false, "review staged changes")
		pr := fs.Bool("pr", false, "also draft a pull request title and description")
		fs.StringVar(&a.Provider, "provider", "", "provider to use")
		asJSON := fs.Bool("json", false, "print the result as JSON on stdout")
		fs.BoolVar(&a.NoCache, "no-cache", false, "review again even if this diff was reviewed before")
		a.Manual = true
		if fs.Parse(args) != nil {
			return app.ExitError
		}
		if *asJSON {
			a.JSON = os.Stdout
		}
		t, err := a.ManualTarget(ctx, *base, *head, *staged, *pr)
		if err != nil {
			u.Error("%v", err)
			return app.ExitError
		}
		return a.Review(ctx, t)
	}

	u.Error("unknown command %q", cmd)
	fmt.Fprint(os.Stderr, usage)
	return app.ExitError
}

func rel(base, p string) string {
	if r, err := filepath.Rel(base, p); err == nil {
		return r
	}
	return p
}
