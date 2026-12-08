package swarm

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"hexilo/engine/fixpack"
	"hexilo/engine/heal"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/store"
)

// PackKey is where a fix pack file is stored.
func PackKey(runID, findingID int64, name string) string {
	return fmt.Sprintf("fixpacks/run_%d/finding_%d/%s", runID, findingID, name)
}

// packCells are the cell types whose findings get a fix pack.
func packCell(t string) bool {
	return t == "page" || t == mission.CellRobots || t == mission.CellSitemap
}

// livePages lists the run's crawled pages, for redirect targets and sitemaps.
type livePages struct {
	once  sync.Once
	pages []string
	err   error
}

func (l *livePages) get(ctx context.Context, e *Engine, runID int64) ([]string, error) {
	l.once.Do(func() {
		cells, err := e.Store.ListCells(ctx, runID)
		if err != nil {
			l.err = err
			return
		}
		for _, c := range cells {
			if c.Type == "page" {
				l.pages = append(l.pages, c.Key)
			}
		}
	})
	return l.pages, l.err
}

// fixPack builds the pack for a website finding. Text it needs (a title, a
// description, an h1) is written by the bee model within the run's budget;
// without a model those parts become steps.
func (e *Engine) fixPack(ctx context.Context, cell *store.Cell, f store.Finding, prop heal.Proposal, hc heal.Cell,
	budget queen.Budget, pages *livePages) (*fixpack.Pack, error) {
	raw, err := e.readCell(ctx, cell.Ref)
	if err != nil {
		return nil, err
	}
	live, err := pages.get(ctx, e, cell.RunID)
	if err != nil {
		return nil, err
	}
	in := fixpack.Input{URL: cell.Key, CellType: cell.Type, Skill: f.Skill, Title: f.Title, Evidence: f.Evidence,
		SuggestedFix: f.SuggestedFix, Context: cell.Context, Content: raw, Pages: live, Written: map[string]string{}}
	if f.Skill == "seo-tags" {
		title := strings.ToLower(f.Title)
		field := ""
		switch {
		case strings.Contains(title, "meta description"):
			// Already written for the fix itself.
			in.Written["description"] = metaContent(prop.After)
		case strings.Contains(title, "title"):
			field = "title"
		case strings.Contains(title, "no h1"):
			field = "h1"
		}
		if field != "" && budget != nil {
			text, err := e.Writer.WriteHead(ctx, budget, field, hc)
			if err != nil {
				return nil, err
			}
			in.Written[field] = text
		}
	}
	deps := fixpack.Deps{
		FetchImage: e.fetchImage,
		Save: func(ctx context.Context, name string, data []byte) error {
			return e.Files.Put(ctx, PackKey(cell.RunID, f.ID, name), bytes.NewReader(data))
		},
		WebP: cwebp(),
	}
	return fixpack.Build(ctx, in, deps), nil
}

// metaContent pulls the content out of a written <meta name="description">.
func metaContent(tag string) string {
	_, rest, ok := strings.Cut(tag, `content="`)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, `"`)
	return strings.NewReplacer("&quot;", `"`, "&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(v)
}

// cwebp returns a WebP encoder backed by the cwebp tool, or nil when it is
// not installed (the engine image installs it; packs then skip WebP copies).
func cwebp() func(context.Context, []byte, int) ([]byte, error) {
	bin, err := exec.LookPath("cwebp")
	if err != nil {
		return nil
	}
	return func(ctx context.Context, data []byte, quality int) ([]byte, error) {
		dir, err := os.MkdirTemp("", "webp")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out.webp")
		if err := os.WriteFile(in, data, 0o600); err != nil {
			return nil, err
		}
		cmd := exec.CommandContext(ctx, bin, "-quiet", "-q", fmt.Sprint(quality), "-metadata", "none", in, "-o", out)
		if msg, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("cwebp: %v: %s", err, bytes.TrimSpace(msg))
		}
		return os.ReadFile(out)
	}
}
