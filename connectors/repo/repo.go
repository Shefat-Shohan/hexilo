// Package repo connects a git repository: it clones it, lists the files
// worth checking, and later writes fix branches back.
//
// Phase 6 works with local repositories only: a repo is a folder under one of
// the configured roots (SWARM_REPO_ROOTS). The engine never runs the repo's
// code here; git is run with hooks disabled, and tests run in a sandbox
// container (see the swarm package).
package repo

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// ErrNotAllowed is returned for a repo outside the configured roots.
var ErrNotAllowed = errors.New("repo: not under an allowed folder")

// Resolve turns a mission's repo path (relative to a root, or absolute) into
// an absolute folder inside one of roots, after following symlinks. It must
// be a git repository.
func Resolve(roots []string, p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", errors.New("repo: no path given")
	}
	var candidates []string
	if filepath.IsAbs(p) {
		candidates = []string{p}
	} else {
		if strings.Contains(filepath.ToSlash(p), "../") || p == ".." {
			return "", ErrNotAllowed
		}
		for _, r := range roots {
			candidates = append(candidates, filepath.Join(r, p))
		}
	}
	for _, c := range candidates {
		real, err := filepath.EvalSymlinks(c)
		if err != nil {
			continue
		}
		real, _ = filepath.Abs(real)
		for _, r := range roots {
			root, err := filepath.EvalSymlinks(r)
			if err != nil {
				continue
			}
			root, _ = filepath.Abs(root)
			if real == root || strings.HasPrefix(real, root+string(filepath.Separator)) {
				if real == root {
					return "", fmt.Errorf("%w: give a repo folder inside %s, not the folder itself", ErrNotAllowed, r)
				}
				if _, err := os.Stat(filepath.Join(real, ".git")); err != nil {
					return "", fmt.Errorf("repo: %s is not a git repository", p)
				}
				return real, nil
			}
		}
	}
	if filepath.IsAbs(p) {
		return "", ErrNotAllowed
	}
	return "", fmt.Errorf("repo: %q not found under %s", p, strings.Join(roots, ", "))
}

// Git runs git with hooks and system config off. dir may be "".
func Git(ctx context.Context, dir string, args ...string) (string, error) {
	// safe.directory: repos under the roots may belong to another user (a
	// bind mount in the engine container); Resolve already limits the paths.
	full := append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.autocrlf=false", "-c", "protocol.file.allow=always",
		"-c", "safe.directory=*"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_NOSYSTEM=1")
	if g := globalConfig(); g != "" {
		cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+g)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

var (
	globalOnce sync.Once
	globalPath string
)

// globalConfig writes a git config with safe.directory=* and returns its
// path. A local push starts git-receive-pack in the target repo without the
// caller's -c options, so the exception must come from a config file.
func globalConfig() string {
	globalOnce.Do(func() {
		p := filepath.Join(os.TempDir(), "swarm-gitconfig")
		if err := os.WriteFile(p, []byte("[safe]\n\tdirectory = *\n"), 0o644); err == nil {
			globalPath = p
		}
	})
	return globalPath
}

// Clone copies src into dst (which must not exist) and returns the commit
// checked out.
func Clone(ctx context.Context, src, dst string) (string, error) {
	if _, err := Git(ctx, "", "clone", "--quiet", "--no-hardlinks", src, dst); err != nil {
		return "", err
	}
	return Git(ctx, dst, "rev-parse", "HEAD")
}

// File is one file worth checking.
type File struct {
	Path  string // slash-separated, relative to the repo root
	Abs   string
	Bytes int
	Lines int
	Lang  string
	Kind  string // code | manifest | config
	Risk  int    // rough score: routes, SQL, auth, secrets; drives demand
}

// MaxFileBytes skips larger files (generated or data files).
const MaxFileBytes = 512 << 10

var skipDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true,
	".next": true, "coverage": true, "__pycache__": true, "target": true, ".venv": true, "venv": true}

var manifests = map[string]bool{"package.json": true, "package-lock.json": true, "yarn.lock": true, "pnpm-lock.yaml": true,
	"go.mod": true, "go.sum": true, "requirements.txt": true, "poetry.lock": true, "Pipfile.lock": true,
	"Gemfile.lock": true, "composer.lock": true, "Cargo.lock": true}

var langs = map[string]string{".js": "javascript", ".mjs": "javascript", ".cjs": "javascript", ".jsx": "javascript",
	".ts": "typescript", ".tsx": "typescript", ".py": "python", ".go": "go", ".rb": "ruby", ".php": "php",
	".java": "java", ".cs": "csharp", ".rs": "rust", ".kt": "kotlin"}

var configExt = map[string]bool{".yml": true, ".yaml": true, ".json": true, ".toml": true, ".ini": true,
	".cfg": true, ".xml": true, ".properties": true, ".conf": true}

// Walk lists a checked-out repo's files worth checking, riskiest first, at
// most max (0 = 2000).
func Walk(root string, max int) ([]File, error) {
	if max <= 0 {
		max = 2000
	}
	var out []File
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil // symlinks and devices are not followed
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		name, ext := d.Name(), strings.ToLower(filepath.Ext(d.Name()))
		f := File{Path: rel, Abs: p}
		switch {
		case manifests[name]:
			f.Kind = "manifest"
		case langs[ext] != "":
			f.Kind, f.Lang = "code", langs[ext]
		case configExt[ext] || strings.HasPrefix(name, ".env") || name == "Dockerfile":
			f.Kind = "config"
		default:
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > MaxFileBytes {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			return nil // unreadable or binary
		}
		f.Bytes, f.Lines = len(b), bytes.Count(b, []byte("\n"))+1
		f.Risk = risk(f, b)
		out = append(out, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Risk != out[j].Risk {
			return out[i].Risk > out[j].Risk
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > max {
		out = out[:max]
	}
	return out, nil
}

var riskRes = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(app|router|server)\.(get|post|put|patch|delete|use|handle)\b|createServer|HandleFunc|@app\.route|req\.(params|query|body|headers)|request\.(args|form|json)`),
	regexp.MustCompile(`(?i)\b(select|insert|update|delete)\b.+\b(from|into|set|where)\b|\.query\(|\.exec\(|\.prepare\(|execute\(`),
	regexp.MustCompile(`(?i)password|secret|token|api[_-]?key|session|auth|admin|owner|permission`),
	regexp.MustCompile(`(?i)child_process|subprocess|os\.system|exec\.Command|eval\(|innerHTML|dangerouslySetInnerHTML`),
}

// Routes and SQL weigh most, then dangerous calls, then sensitive words.
var riskWeight = []int{4, 4, 2, 3}

// risk is a cheap first guess at where problems hide, so busy bees start
// with request handlers, queries and secrets rather than test helpers.
func risk(f File, b []byte) int {
	if f.Kind == "manifest" {
		return 20
	}
	n := 0
	for i, re := range riskRes {
		n += len(re.FindAllIndex(b, 50)) * riskWeight[i]
	}
	if strings.Contains(f.Path, "test") || strings.Contains(f.Path, "spec") {
		n /= 4
	}
	return n
}
