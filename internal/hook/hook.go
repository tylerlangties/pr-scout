// Package hook installs and removes pr-scout's git pre-push hook.
package hook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tylerlangties/pr-scout/internal/git"
)

const marker = "# managed by pr-scout"

// Script is the pre-push hook. It skips quietly if prscout is not installed,
// so cloning a repo that uses it never breaks a teammate's push.
const Script = `#!/bin/sh
` + marker + `: remove with "prscout uninstall"
if ! command -v prscout >/dev/null 2>&1; then
  echo "pr-scout: prscout not found on PATH, skipping review" >&2
  exit 0
fi
exec prscout hook pre-push "$@"
`

// Path returns where the pre-push hook lives, honoring core.hooksPath.
func Path(ctx context.Context, repo string) (string, error) {
	p, err := git.Run(ctx, repo, "rev-parse", "--git-path", "hooks/pre-push")
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(repo, p)
	}
	return p, nil
}

// Install writes the hook. An existing hook that pr-scout did not write is
// kept as pre-push.backup when force is set, and otherwise left alone.
func Install(ctx context.Context, repo string, force bool) (string, error) {
	p, err := Path(ctx, repo)
	if err != nil {
		return "", err
	}
	existing, err := os.ReadFile(p)
	switch {
	case err == nil && !strings.Contains(string(existing), marker):
		if !force {
			return p, fmt.Errorf("%s already exists and was not written by pr-scout; rerun with --force to move it to pre-push.backup", p)
		}
		if err := os.Rename(p, p+".backup"); err != nil {
			return p, err
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return p, err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return p, err
	}
	return p, os.WriteFile(p, []byte(Script), 0o755)
}

// Uninstall removes the hook if pr-scout wrote it.
func Uninstall(ctx context.Context, repo string) (string, error) {
	p, err := Path(ctx, repo)
	if err != nil {
		return "", err
	}
	existing, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return p, errors.New("no pre-push hook installed")
	}
	if err != nil {
		return p, err
	}
	if !strings.Contains(string(existing), marker) {
		return p, fmt.Errorf("%s was not written by pr-scout; leaving it alone", p)
	}
	if err := os.Remove(p); err != nil {
		return p, err
	}
	if _, err := os.Stat(p + ".backup"); err == nil {
		return p, os.Rename(p+".backup", p)
	}
	return p, nil
}
