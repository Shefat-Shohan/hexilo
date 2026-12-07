package swarm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"hexilo/connectors/repo"
	"hexilo/engine/mission"
	"hexilo/engine/store"
)

// repoDir resolves a repo mission's folder; a folder that moved out of the
// roots fails the run instead of retrying.
func (e *Engine) repoDir(m *mission.Mission) (string, error) {
	dir, err := repo.Resolve(e.RepoRoots, m.Source.Path)
	if err != nil {
		return "", &permanentError{err.Error()}
	}
	return dir, nil
}

// workDir is where temporary clones go.
func (e *Engine) workDir() string {
	if e.WorkDir != "" {
		return e.WorkDir
	}
	return filepath.Join(os.TempDir(), "swarm-repos")
}

// fileRef is where a repo file's content is stored for a run.
func fileRef(runID int64, path string) string {
	return fmt.Sprintf("repos/run_%d/files/%s", runID, path)
}

// mapRepo clones the repository, stores every file worth checking, and
// makes each one a cell. The clone is deleted afterwards; fixes check the
// same commit out again.
func (e *Engine) mapRepo(ctx context.Context, runID int64, m *mission.Mission) ([]store.NewCell, error) {
	src, err := e.repoDir(m)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(e.workDir(), 0o755); err != nil {
		return nil, err
	}
	clone := filepath.Join(e.workDir(), fmt.Sprintf("run_%d", runID))
	_ = os.RemoveAll(clone) // left over from a crashed attempt
	defer os.RemoveAll(clone)
	commit, err := repo.Clone(ctx, src, clone)
	if err != nil {
		return nil, err
	}
	files, err := repo.Walk(clone, m.Source.MaxFiles)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, &permanentError{"the repository has no code, manifest or config files to check"}
	}
	branch, _ := repo.Git(ctx, src, "rev-parse", "--abbrev-ref", "HEAD")
	slog.Info("repo read", "run", runID, "repo", m.Source.Path, "commit", commit, "files", len(files))
	e.Store.Log(ctx, runID, "info", fmt.Sprintf("Read %d files at commit %s (%s). Request handlers, queries and secrets are checked first.",
		len(files), commit[:min(12, len(commit))], branch))

	cells := make([]store.NewCell, 0, len(files))
	for _, f := range files {
		b, err := os.ReadFile(f.Abs)
		if err != nil {
			return nil, err
		}
		ref := fileRef(runID, f.Path)
		if err := e.Files.Put(ctx, ref, bytes.NewReader(b)); err != nil {
			return nil, err
		}
		cctx, err := jsonRoundTrip(map[string]any{
			"path": f.Path, "lang": f.Lang, "kind": f.Kind, "lines": f.Lines, "bytes": f.Bytes,
			"risk": f.Risk, "commit": commit, "repo": m.Source.Path, "branch": branch,
		})
		if err != nil {
			return nil, err
		}
		demand := float64(f.Risk)
		if m.Priority != "" {
			demand, _ = cctx[m.Priority].(float64)
		}
		cells = append(cells, store.NewCell{Key: f.Path, Type: m.Cell, Ref: ref, Context: cctx, Demand: demand})
	}
	return cells, nil
}

var errNoSandbox = errors.New("no test sandbox: code fixes cannot be proven on this engine")
