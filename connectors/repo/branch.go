package repo

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Worktree is a private checkout of a repo at one commit, with changes
// written into it. Close removes it.
type Worktree struct {
	Dir    string
	parent string
}

// Close deletes the checkout.
func (w *Worktree) Close() { _ = os.RemoveAll(w.parent) }

// Checkout clones src into a new folder under tmpRoot at commit base.
func Checkout(ctx context.Context, src, base, tmpRoot string) (*Worktree, error) {
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		return nil, err
	}
	parent, err := os.MkdirTemp(tmpRoot, "wt-")
	if err != nil {
		return nil, err
	}
	w := &Worktree{Dir: filepath.Join(parent, "repo"), parent: parent}
	if _, err := Clone(ctx, src, w.Dir); err != nil {
		w.Close()
		return nil, err
	}
	if _, err := Git(ctx, w.Dir, "checkout", "--quiet", "--detach", base); err != nil {
		w.Close()
		return nil, err
	}
	return w, nil
}

// SafePath checks a repo-relative path a fixer wants to write.
func SafePath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || path.Clean(p) != p ||
		p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, ".git/") || p == ".git" {
		return fmt.Errorf("repo: refusing to write %q", p)
	}
	return nil
}

// Write puts files (repo-relative path -> content) into the checkout.
func (w *Worktree) Write(files map[string]string) error {
	for p, content := range files {
		if err := SafePath(p); err != nil {
			return err
		}
		full := filepath.Join(w.Dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Read returns a file of the checkout.
func (w *Worktree) Read(p string) (string, error) {
	if err := SafePath(p); err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(w.Dir, filepath.FromSlash(p)))
	return string(b), err
}

// Diff is the unified diff of the checkout against its commit, new files included.
func (w *Worktree) Diff(ctx context.Context) (string, error) {
	if _, err := Git(ctx, w.Dir, "add", "-A"); err != nil {
		return "", err
	}
	return Git(ctx, w.Dir, "diff", "--cached", "--no-color", "--no-ext-diff")
}

// Files returns every tracked-or-new file of the checkout (outside .git and
// skipped folders), for copying into a sandbox.
func (w *Worktree) Files(limit int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	var total int64
	err := filepath.WalkDir(w.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != w.Dir && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(w.Dir, p)
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		total += int64(len(b))
		if total > limit {
			return fmt.Errorf("repo is larger than %d bytes", limit)
		}
		out[filepath.ToSlash(rel)] = b
		return nil
	})
	return out, err
}

// CommitAndPush commits the checkout's changes on a new branch and pushes
// that branch to the source repo. It never touches the source's checked-out
// branch or working tree. It returns the commit.
func (w *Worktree) CommitAndPush(ctx context.Context, branch, message string) (string, error) {
	if _, err := Git(ctx, w.Dir, "checkout", "--quiet", "-b", branch); err != nil {
		return "", err
	}
	if _, err := Git(ctx, w.Dir, "add", "-A"); err != nil {
		return "", err
	}
	if _, err := Git(ctx, w.Dir, "-c", "user.name=Swarm", "-c", "user.email=swarm@localhost", "commit", "--quiet", "-m", message); err != nil {
		return "", err
	}
	commit, err := Git(ctx, w.Dir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if _, err := Git(ctx, w.Dir, "push", "--quiet", "origin", branch+":refs/heads/"+branch); err != nil {
		return "", err
	}
	return commit, nil
}
