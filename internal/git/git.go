// Package git wraps the git commands pr-scout needs.
package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// ZeroSHA is what git sends for a ref that does not exist on one side.
const ZeroSHA = "0000000000000000000000000000000000000000"

// Run executes git with args in dir and returns trimmed stdout.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// RepoRoot returns the top-level directory of the repo containing dir.
func RepoRoot(ctx context.Context, dir string) (string, error) {
	return Run(ctx, dir, "rev-parse", "--show-toplevel")
}

// PushUpdate is one line of the pre-push hook's stdin.
type PushUpdate struct {
	LocalRef, LocalSHA, RemoteRef, RemoteSHA string
}

// IsDelete reports whether the push deletes the remote ref.
func (u PushUpdate) IsDelete() bool { return u.LocalSHA == ZeroSHA }

// IsNewBranch reports whether the remote ref does not exist yet.
func (u PushUpdate) IsNewBranch() bool { return u.RemoteSHA == ZeroSHA }

// ParsePrePush reads the "<local ref> <local sha> <remote ref> <remote sha>"
// lines git writes to a pre-push hook.
func ParsePrePush(r io.Reader) ([]PushUpdate, error) {
	var ups []PushUpdate
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		if len(f) != 4 {
			return nil, fmt.Errorf("unexpected pre-push input line: %q", sc.Text())
		}
		ups = append(ups, PushUpdate{f[0], f[1], f[2], f[3]})
	}
	return ups, sc.Err()
}

// DefaultBranchRef finds the branch new work is compared against, such as
// origin/main. preferred, if set, is tried first.
func DefaultBranchRef(ctx context.Context, dir, remote, preferred string) (string, error) {
	var candidates []string
	if preferred != "" {
		candidates = append(candidates, remote+"/"+preferred, preferred)
	}
	if head, err := Run(ctx, dir, "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD"); err == nil {
		candidates = append(candidates, head)
	}
	candidates = append(candidates, remote+"/main", remote+"/master", "main", "master")
	for _, c := range candidates {
		if _, err := Run(ctx, dir, "rev-parse", "--verify", "--quiet", c+"^{commit}"); err == nil {
			return c, nil
		}
	}
	return "", errors.New("could not find a base branch to compare against; set base_branch in .prscout.yml")
}

// HasCommit reports whether sha exists locally.
func HasCommit(ctx context.Context, dir, sha string) bool {
	_, err := Run(ctx, dir, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// MergeBase returns the best common ancestor of a and b.
func MergeBase(ctx context.Context, dir, a, b string) (string, error) {
	return Run(ctx, dir, "merge-base", a, b)
}

// FileStat is one changed file from `git diff --numstat`.
type FileStat struct {
	Path           string
	Added, Deleted int
	Binary         bool
}

// Range identifies the changes under review. Base empty plus Staged means
// the index compared with HEAD.
type Range struct {
	Base, Head string
	Staged     bool
}

func (r Range) diffArgs() []string {
	if r.Staged {
		return []string{"diff", "--cached"}
	}
	return []string{"diff", r.Base, r.Head}
}

// ChangedFiles lists files changed in r.
func ChangedFiles(ctx context.Context, dir string, r Range) ([]FileStat, error) {
	out, err := Run(ctx, dir, append(r.diffArgs(), "--numstat", "--no-renames", "-z")...)
	if err != nil {
		return nil, err
	}
	var files []FileStat
	for _, rec := range strings.Split(out, "\x00") {
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			continue
		}
		fs := FileStat{Path: f[2]}
		if f[0] == "-" {
			fs.Binary = true
		} else {
			fs.Added, _ = strconv.Atoi(f[0])
			fs.Deleted, _ = strconv.Atoi(f[1])
		}
		files = append(files, fs)
	}
	return files, nil
}

// Diff returns the unified diff of r limited to paths.
func Diff(ctx context.Context, dir string, r Range, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	args := append(r.diffArgs(), "--no-color", "--no-ext-diff", "--no-renames", "-U5", "--")
	return Run(ctx, dir, append(args, paths...)...)
}

// CommitSubjects lists commit subjects in r, oldest first.
func CommitSubjects(ctx context.Context, dir string, r Range) ([]string, error) {
	if r.Staged {
		return nil, nil
	}
	out, err := Run(ctx, dir, "log", "--reverse", "--format=%s", r.Base+".."+r.Head)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}
