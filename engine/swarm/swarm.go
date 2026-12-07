// Package swarm runs missions: a River job per stage (map → scan → verify →
// heal, see heal.go),
// with bees inside the scan stage claiming cells from Postgres.
//
//	map:    split the hive into cells, store their content, assign demand
//	scan:   N bees claim the highest-demand pending cell (SKIP LOCKED), run the
//	        mission's skills on it, and report findings as "suspected"
//	verify: the queen confirms, rejects or merges each suspected finding,
//	        within the run's LLM budget; the run is then completed
//
// Every stage is idempotent, so River can retry it after a crash.
package swarm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"golang.org/x/sync/errgroup"

	"hexilo/connectors/repo"
	"hexilo/connectors/website"
	"hexilo/engine/aiskill"
	"hexilo/engine/design"
	"hexilo/engine/heal"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/report"
	"hexilo/engine/skill"
	"hexilo/engine/storage"
	"hexilo/engine/store"
)

// ErrUnknownMission is returned by StartRun for a mission that is not loaded.
var ErrUnknownMission = errors.New("swarm: unknown mission")

// ErrInvalidRun is returned by StartRun when the request cannot run as given
// (bad URL, host not allowed, URL missing). The message is safe to show.
var ErrInvalidRun = errors.New("swarm: invalid run")

// maxCellBytes caps how much content a bee loads for one cell.
const maxCellBytes = 20 << 20

// Engine wires the stores, skills and queen to River.
type Engine struct {
	Store    *store.Store
	Files    storage.Storage
	Skills   *skill.Registry
	Exec     *skill.Executor
	Queen    *queen.Queen
	Missions map[string]*mission.Mission // read-only after startup

	// Website runs: only hosts on this list may be crawled ("example.com",
	// "*.example.com", or "*" for any). Empty refuses every website run.
	// This stands in for ownership verification until Phase 7.
	AllowedHosts      []string
	CrawlAllowPrivate bool // allow private/loopback crawl targets (local testing only)
	// Renderer loads JavaScript-built pages in a browser; nil reads plain HTML only.
	Renderer website.Renderer
	// Writer prepares fixes; its model writes text where rules cannot (nil
	// or no Provider: rules only, and a person writes the rest).
	Writer *heal.Writer

	// Repo runs: only git repositories inside these folders may be read.
	RepoRoots []string
	// WorkDir holds temporary clones and checkouts (deleted after use).
	WorkDir string
	// Sandbox runs a repo's tests for code fixes; nil means code fixes are
	// offered as unproven suggestions.
	Sandbox *Sandbox
	// Shooter renders built pages for image runs; nil refuses them.
	Shooter *Shooter

	river *river.Client[pgx.Tx]
	host  string
}

// Start creates the River client and starts processing jobs.
func (e *Engine) Start(ctx context.Context, pool *pgxpool.Pool, maxWorkers int) error {
	e.host, _ = os.Hostname()
	workers := river.NewWorkers()
	river.AddWorker(workers, &mapWorker{e: e})
	river.AddWorker(workers, &scanWorker{e: e})
	river.AddWorker(workers, &verifyWorker{e: e})
	river.AddWorker(workers, &healWorker{e: e})
	river.AddWorker(workers, &applyWorker{e: e})

	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: maxWorkers}},
		Workers: workers,
		Logger:  slog.Default(),
	})
	if err != nil {
		return fmt.Errorf("swarm: river client: %w", err)
	}
	e.river = client
	if err := client.Start(ctx); err != nil {
		return err
	}
	e.resumeApplies(ctx)
	return nil
}

// Stop waits for running jobs to finish (or ctx to expire).
func (e *Engine) Stop(ctx context.Context) error {
	if e.river == nil {
		return nil
	}
	return e.river.Stop(ctx)
}

// RunRequest starts a run. BudgetUSD < 0 uses the mission's budget; URL
// overrides a website mission's start URL, Repo a repo mission's folder.
type RunRequest struct {
	Mission   string
	BudgetUSD float64
	URL       string
	Repo      string
	// Image missions: a design path under the roots, or the design itself
	// (PNG or JPEG bytes), and what the page is for.
	Image        string
	ImageData    []byte
	Instructions string
}

// StartRun creates a run for a mission and enqueues its map stage in the
// same transaction.
func (e *Engine) StartRun(ctx context.Context, req RunRequest) (int64, error) {
	m, ok := e.Missions[req.Mission]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnknownMission, req.Mission)
	}
	if req.URL != "" {
		var err error
		if m, err = m.WithURL(req.URL); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidRun, err)
		}
	}
	if req.Repo != "" {
		var err error
		if m, err = m.WithRepo(req.Repo); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidRun, err)
		}
	}
	if len(req.ImageData) > 0 || req.Image != "" || req.Instructions != "" {
		image := req.Image
		if len(req.ImageData) > 0 {
			img, err := design.Decode(req.ImageData)
			if err != nil {
				return 0, fmt.Errorf("%w: %v", ErrInvalidRun, err)
			}
			png := design.PNG(img)
			sum := sha256.Sum256(png)
			key := hex.EncodeToString(sum[:])
			if err := e.Files.Put(ctx, UploadKey(key), bytes.NewReader(png)); err != nil {
				return 0, err
			}
			image = "upload:" + key
		}
		var err error
		if m, err = m.WithImage(image, req.Instructions); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidRun, err)
		}
	}
	if m.Source.Type == "image" {
		if e.Shooter == nil {
			return 0, fmt.Errorf("%w: building from an image needs Docker and the browser skill image", ErrInvalidRun)
		}
		if e.provider() == nil {
			return 0, fmt.Errorf("%w: building from an image needs a model (SWARM_LLM_PROVIDER)", ErrInvalidRun)
		}
		if m.Source.Image == "" {
			return 0, fmt.Errorf("%w: upload a design image", ErrInvalidRun)
		}
		if !strings.HasPrefix(m.Source.Image, "upload:") {
			if _, err := resolveFile(e.RepoRoots, m.Source.Image); err != nil {
				return 0, fmt.Errorf("%w: %v", ErrInvalidRun, err)
			}
		}
	}
	if m.Source.Type == "repo" {
		if m.Source.Path == "" {
			return 0, fmt.Errorf("%w: mission %q needs a repo path", ErrInvalidRun, m.Name)
		}
		if _, err := repo.Resolve(e.RepoRoots, m.Source.Path); err != nil {
			return 0, fmt.Errorf("%w: %v", ErrInvalidRun, err)
		}
	}
	if m.Source.Type == "website" {
		if m.Source.URL == "" {
			return 0, fmt.Errorf("%w: mission %q needs a url", ErrInvalidRun, m.Name)
		}
		if err := e.hostAllowed(m.Source.URL); err != nil {
			return 0, err
		}
	}
	budgetUSD := req.BudgetUSD
	if budgetUSD < 0 {
		budgetUSD = m.Budget.MaxUSD
	}
	snapshot, err := json.Marshal(m)
	if err != nil {
		return 0, err
	}
	var runID int64
	err = pgx.BeginFunc(ctx, e.Store.Pool, func(tx pgx.Tx) error {
		kind, key := hiveIdentity(m)
		runID, err = store.CreateRun(ctx, tx, kind, key, m.Name, m.Name, snapshot, budgetUSD)
		if err != nil {
			return err
		}
		_, err = e.river.InsertTx(ctx, tx, MapArgs{RunID: runID}, nil)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("swarm: start run: %w", err)
	}
	slog.Info("run queued", "run", runID, "mission", m.Name, "budget_usd", budgetUSD)
	return runID, nil
}

// MissionList returns the loaded missions sorted by name.
func (e *Engine) MissionList() []*mission.Mission {
	out := make([]*mission.Mission, 0, len(e.Missions))
	for _, m := range e.Missions {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// hiveIdentity names the hive a mission works on. An inline list belongs to
// its mission; a website is its origin (scheme + host); a repo its path.
func hiveIdentity(m *mission.Mission) (kind, key string) {
	if m.Source.Type == "repo" {
		return "repo", "repo:" + strings.TrimSuffix(filepath.ToSlash(filepath.Clean(m.Source.Path)), "/")
	}
	if m.Source.Type == "website" {
		if u, err := url.Parse(m.Source.URL); err == nil {
			return "website", strings.ToLower(u.Scheme + "://" + u.Host)
		}
	}
	return m.Source.Type, "mission:" + m.Name
}

// hostAllowed checks a crawl target against AllowedHosts.
func (e *Engine) hostAllowed(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: bad url", ErrInvalidRun)
	}
	if HostAllowed(e.AllowedHosts, u.Hostname()) {
		return nil
	}
	return fmt.Errorf("%w: host %q is not in SWARM_ALLOWED_HOSTS", ErrInvalidRun, u.Hostname())
}

// HostAllowed reports whether host matches an allowlist entry: an exact
// host, "*.example.com" (subdomains and example.com itself), or "*".
func HostAllowed(allowed []string, host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	for _, a := range allowed {
		a = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(a)), ".")
		switch {
		case a == "":
		case a == "*":
			return true
		case strings.HasPrefix(a, "*."):
			base := a[2:]
			if host == base || strings.HasSuffix(host, "."+base) {
				return true
			}
		case host == a:
			return true
		}
	}
	return false
}

func (e *Engine) loadRun(ctx context.Context, runID int64) (*store.Run, *mission.Mission, error) {
	run, err := e.Store.GetRun(ctx, runID)
	if err != nil {
		return nil, nil, err
	}
	var m mission.Mission
	if err := json.Unmarshal(run.Mission, &m); err != nil {
		return nil, nil, fmt.Errorf("swarm: run %d mission snapshot: %w", runID, err)
	}
	return run, &m, nil
}

// failOnLastAttempt marks the run failed when River will not retry again.
func (e *Engine) failOnLastAttempt(attempt, maxAttempts int, runID int64, stage string, err error) error {
	if err == nil {
		return nil
	}
	var snooze *river.JobSnoozeError
	if errors.As(err, &snooze) {
		return err
	}
	slog.Error("stage failed", "run", runID, "stage", stage, "attempt", attempt, "err", err)
	if attempt >= maxAttempts {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if ferr := e.Store.FailRun(ctx, runID, fmt.Sprintf("%s: %v", stage, err)); ferr != nil {
			slog.Error("mark run failed", "run", runID, "err", ferr)
		}
		e.Store.Log(ctx, runID, "error", fmt.Sprintf("Run failed in %s: %v", stage, err))
	} else {
		e.Store.Log(context.Background(), runID, "warn", fmt.Sprintf("%s hit an error and will retry (attempt %d of %d)", stage, attempt, maxAttempts))
	}
	return err
}

// ---------- map ----------

type MapArgs struct {
	RunID int64 `json:"run_id"`
}

func (MapArgs) Kind() string { return "swarm.map" }
func (MapArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type mapWorker struct {
	river.WorkerDefaults[MapArgs]
	e *Engine
}

// Timeout: a website crawl is rate-limited, so mapping can take a while.
func (w *mapWorker) Timeout(*river.Job[MapArgs]) time.Duration { return 2 * time.Hour }

func (w *mapWorker) Work(ctx context.Context, job *river.Job[MapArgs]) error {
	return w.e.failOnLastAttempt(job.Attempt, job.MaxAttempts, job.Args.RunID, "map", w.e.mapRun(ctx, job.Args.RunID))
}

func (e *Engine) mapRun(ctx context.Context, runID int64) error {
	run, m, err := e.loadRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.State != store.RunQueued && run.State != store.RunMapping {
		return nil // already past this stage
	}
	if err := store.SetRunState(ctx, e.Store.Pool, runID, store.RunMapping); err != nil {
		return err
	}
	switch m.Source.Type {
	case "website":
		e.Store.Log(ctx, runID, "info", "Crawling "+m.Source.URL+" (robots.txt first, then politely)")
	case "repo":
		e.Store.Log(ctx, runID, "info", "Reading repository "+m.Source.Path)
	case "image":
		e.Store.Log(ctx, runID, "info", "The queen is reading the design")
	}

	var cells []store.NewCell
	switch m.Source.Type {
	case "list":
		cells, err = e.mapList(ctx, runID, m)
	case "website":
		cells, err = e.mapWebsite(ctx, runID, m)
	case "repo":
		cells, err = e.mapRepo(ctx, runID, m)
	case "image":
		cells, err = e.mapImage(ctx, run, m)
	default:
		err = fmt.Errorf("source type %q has no connector yet", m.Source.Type)
	}
	var perm *permanentError
	if errors.As(err, &perm) {
		// Retrying would not help (robots.txt forbids it, nothing to scan):
		// fail the run now instead of crawling the site three times.
		slog.Warn("run cannot be mapped", "run", runID, "err", perm.msg)
		e.Store.Log(ctx, runID, "error", "Cannot map the hive: "+perm.msg)
		return e.Store.FailRun(ctx, runID, "map: "+perm.msg)
	}
	if err != nil {
		return err
	}
	// Version 1 of the queen's broadcast, before any bee claims a cell.
	if err := e.firstBroadcast(ctx, run, m, len(cells)); err != nil {
		return fmt.Errorf("first broadcast: %w", err)
	}

	return pgx.BeginFunc(ctx, e.Store.Pool, func(tx pgx.Tx) error {
		if err := store.InsertCells(ctx, tx, runID, cells); err != nil {
			return err
		}
		if err := store.SetRunState(ctx, tx, runID, store.RunScanning); err != nil {
			return err
		}
		_, err := e.river.InsertTx(ctx, tx, ScanArgs{RunID: runID}, nil)
		slog.Info("run mapped", "run", runID, "cells", len(cells))
		if err == nil {
			err = store.AppendLog(ctx, tx, runID, "info",
				fmt.Sprintf("Hive mapped: %d cells. %d bees start on the busiest first.", len(cells), m.Bees))
		}
		return err
	})
}

// permanentError marks a map failure that a retry would repeat.
type permanentError struct{ msg string }

func (p *permanentError) Error() string { return p.msg }

func (e *Engine) mapList(ctx context.Context, runID int64, m *mission.Mission) ([]store.NewCell, error) {
	cells := make([]store.NewCell, 0, len(m.Source.Cells))
	for i, c := range m.Source.Cells {
		// Keys, not paths: the database stores the storage key.
		ref := fmt.Sprintf("cells/run_%d/%05d.txt", runID, i+1)
		if err := e.Files.Put(ctx, ref, strings.NewReader(c.Content)); err != nil {
			return nil, err
		}
		cctx := c.Context
		if cctx == nil {
			cctx = map[string]any{} // the column is NOT NULL
		}
		cells = append(cells, store.NewCell{Key: c.Key, Type: m.Cell, Ref: ref, Context: cctx, Demand: m.Demand(c)})
	}
	return cells, nil
}

// mapWebsite crawls the site; every HTML page that answered 2xx becomes a
// cell. Broken pages are reported through the pages that link to them.
func (e *Engine) mapWebsite(ctx context.Context, runID int64, m *mission.Mission) ([]store.NewCell, error) {
	// Checked again here: the allowlist may have changed since the run was queued.
	if err := e.hostAllowed(m.Source.URL); err != nil {
		return nil, &permanentError{strings.TrimPrefix(err.Error(), ErrInvalidRun.Error()+": ")}
	}
	cfg := website.Config{
		StartURL:      m.Source.URL,
		MaxPages:      m.Source.MaxPages,
		MaxDepth:      m.Source.MaxDepth,
		RatePerSecond: m.Source.RatePerSecond,
		CheckExternal: m.Source.CheckExternal == nil || *m.Source.CheckExternal,
		MaxLinkChecks: m.Source.MaxLinkChecks,
		AllowPrivate:  e.CrawlAllowPrivate,
		Render:        m.Source.Render,
	}
	if e.Renderer != nil {
		cfg.Renderer = e.Renderer
	}
	res, err := website.Crawl(ctx, cfg)
	if errors.Is(err, website.ErrBlockedAddress) || errors.Is(err, website.ErrBadCertificate) {
		return nil, &permanentError{err.Error()}
	}
	if err != nil {
		return nil, err
	}
	slog.Info("site crawled", "run", runID, "url", m.Source.URL, "pages", len(res.Pages),
		"robots_skipped", res.Skipped, "links_checked", res.LinksChecked, "rendered", res.Rendered, "took", res.Duration.Round(time.Millisecond))
	how := "plain HTML"
	if res.Rendered {
		how = "rendered in a browser (the site is built with JavaScript)"
	}
	e.Store.Log(ctx, runID, "info", fmt.Sprintf("Crawled %d pages, %s; %d skipped by robots.txt; %d links checked",
		len(res.Pages), how, res.Skipped, res.LinksChecked))
	if res.RenderError != "" {
		slog.Warn("pages read as plain HTML: browser rendering failed", "run", runID, "err", res.RenderError)
		e.Store.Log(ctx, runID, "warn", "Browser rendering failed, so pages were read as plain HTML: "+res.RenderError)
	}

	cells := make([]store.NewCell, 0, len(res.Pages))
	for _, p := range res.Pages {
		if p.Status < 200 || p.Status > 299 {
			continue
		}
		ref := fmt.Sprintf("pages/run_%d/%05d.html", runID, len(cells)+1)
		if err := e.Files.Put(ctx, ref, bytes.NewReader(p.HTML)); err != nil {
			return nil, err
		}
		fields := map[string]any{
			"url": p.URL, "status": p.Status, "depth": p.Depth, "inlinks": p.Inlinks,
			"fetch_ms": p.FetchMS, "bytes": len(p.HTML), "title": p.Title, "rendered": p.Rendered,
		}
		for k, v := range pageFacts(p) {
			fields[k] = v
		}
		if len(p.NearDuplicates) > 0 {
			fields["near_duplicates"] = p.NearDuplicates
		}
		// The certificate belongs to the host; it is reported once, on the start page.
		if p.Depth == 0 && res.TLS != nil {
			fields["tls"] = res.TLS
		}
		for k, v := range linkFields(p) {
			fields[k] = v
		}
		// Site-wide duplicates are only known from a full crawl: a re-check of
		// one page keeps these and compares the page's new title with them.
		if len(p.SameTitle) > 0 {
			fields["same_title"] = map[string]any{"text": p.Title, "pages": p.SameTitle}
		}
		if len(p.SameDescription) > 0 {
			fields["same_description"] = map[string]any{"text": p.Description, "pages": p.SameDescription}
		}
		cctx, err := jsonRoundTrip(fields)
		if err != nil {
			return nil, err
		}
		demand := float64(p.Inlinks)
		if m.Priority != "" {
			demand, _ = cctx[m.Priority].(float64)
		}
		cells = append(cells, store.NewCell{Key: p.URL, Type: m.Cell, Ref: ref, Context: cctx, Demand: demand})
	}
	if len(cells) == 0 {
		return nil, &permanentError{fmt.Sprintf("no HTML pages could be fetched from %s", m.Source.URL)}
	}
	// The sitemap is one more cell (type sitemap): only sitemap skills see it.
	if sm := res.Sitemap; sm != nil && sm.URL != "" && e.runsOn(m, mission.CellSitemap) {
		c, err := e.sitemapCell(ctx, runID, sm, fmt.Sprintf("sitemaps/run_%d/sitemap.xml", runID))
		if err != nil {
			return nil, err
		}
		cells = append(cells, c)
	}
	if rb := res.Robots; rb != nil && e.runsOn(m, mission.CellRobots) {
		c, err := e.robotsCell(ctx, rb, fmt.Sprintf("sitemaps/run_%d/robots.txt", runID))
		if err != nil {
			return nil, err
		}
		cells = append(cells, c)
	}
	return cells, nil
}

// runsOn reports whether one of the mission's skills names cellType.
func (e *Engine) runsOn(m *mission.Mission, cellType string) bool {
	for _, name := range m.Skills {
		if s, ok := e.Skills.Get(name); ok && s.Lists(cellType) {
			return true
		}
	}
	return false
}

// sitemapBodyBytes caps the sitemap XML kept as the cell's content.
const sitemapBodyBytes = 256 << 10

// sitemapCell stores what the crawl learned about the sitemap as a cell,
// with its XML at ref.
func (e *Engine) sitemapCell(ctx context.Context, runID int64, sm *website.Sitemap, ref string) (store.NewCell, error) {
	body := sm.Body
	if len(body) > sitemapBodyBytes {
		body = body[:sitemapBodyBytes]
	}
	if err := e.Files.Put(ctx, ref, bytes.NewReader(body)); err != nil {
		return store.NewCell{}, err
	}
	cctx, err := jsonRoundTrip(sitemapFields(sm))
	if err != nil {
		return store.NewCell{}, err
	}
	// Demand 0: checked after the pages most of the site links to.
	return store.NewCell{Key: sm.URL, Type: mission.CellSitemap, Ref: ref, Context: cctx}, nil
}

// sitemapFields is what the sitemap skill reads.
func sitemapFields(sm *website.Sitemap) map[string]any {
	results := func(rs []website.LinkResult) []any {
		out := make([]any, 0, len(rs))
		for _, r := range rs {
			m := map[string]any{"url": r.URL, "status": r.Status, "error": r.Error}
			if len(r.Redirects) > 0 {
				m["redirects"] = r.Redirects
			}
			out = append(out, m)
		}
		return out
	}
	return map[string]any{
		"url": sm.URL, "found": sm.Found, "status": sm.Status, "error": sm.Error, "inlinks": 0,
		"files": sm.Files, "failed_files": results(sm.Failed), "skipped_files": sm.Skipped,
		"listed": len(sm.URLs), "other_host": sm.OtherHost, "truncated": sm.Truncated,
		"problems": results(sm.Problems), "blocked": sm.Blocked, "unchecked": sm.Unchecked,
	}
}

// jsonRoundTrip gives context the same JSON types it has when read back.
// linkFields is what the crawler's link checks found for a page: broken and
// redirected links, images and the canonical URL. The broken-links,
// redirect-chains, images and seo-tags skills read these.
func linkFields(p *website.Page) map[string]any {
	result := func(r website.LinkResult) map[string]any {
		m := map[string]any{"url": r.URL, "status": r.Status, "error": r.Error, "internal": r.Internal}
		if len(r.Redirects) > 0 {
			m["redirects"] = r.Redirects
		}
		if r.Bytes > 0 {
			m["bytes"] = r.Bytes
		}
		if r.Type != "" {
			m["type"] = r.Type
		}
		return m
	}
	list := func(rs []website.LinkResult) []any {
		out := make([]any, 0, len(rs))
		for _, r := range rs {
			out = append(out, result(r))
		}
		return out
	}
	f := map[string]any{
		"links_total": len(p.Links), "links_checked": p.Checked,
		"bad_links": list(p.BadLinks), "redirected_links": list(p.RedirectedLinks), "images": list(p.Images),
	}
	if p.Canonical != "" {
		f["canonical"] = p.Canonical
		if p.CanonicalCheck != nil {
			f["canonical_check"] = result(*p.CanonicalCheck)
		}
	}
	return f
}

func jsonRoundTrip(in map[string]any) (map[string]any, error) {
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(b, &out)
}

// ---------- scan ----------

type ScanArgs struct {
	RunID int64 `json:"run_id"`
}

func (ScanArgs) Kind() string { return "swarm.scan" }
func (ScanArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type scanWorker struct {
	river.WorkerDefaults[ScanArgs]
	e *Engine
}

// Timeout: a scan lasts as long as its cells take.
func (w *scanWorker) Timeout(*river.Job[ScanArgs]) time.Duration { return 6 * time.Hour }

func (w *scanWorker) Work(ctx context.Context, job *river.Job[ScanArgs]) error {
	return w.e.failOnLastAttempt(job.Attempt, job.MaxAttempts, job.Args.RunID, "scan", w.e.scanRun(ctx, job.Args.RunID))
}

// staleClaim is how long a cell may stay claimed before another bee may
// take it over (the claiming engine probably crashed).
const staleClaim = 15 * time.Minute

func (e *Engine) scanRun(ctx context.Context, runID int64) error {
	run, m, err := e.loadRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.State != store.RunScanning {
		return nil
	}
	if n, err := e.Store.ResetStaleClaims(ctx, runID, staleClaim); err != nil {
		return err
	} else if n > 0 {
		slog.Warn("recovered stale cell claims", "run", runID, "cells", n)
	}

	h := &hive{e: e, runID: runID, m: m, skills: map[string]*skill.Skill{}, queenBudget: e.queenBudget(run, "escalation")}
	skills := make([]*skill.Skill, 0, len(m.Skills))
	for _, name := range m.Skills {
		s, ok := e.Skills.Get(name)
		if !ok {
			return fmt.Errorf("skill %q is not installed on this engine", name)
		}
		skills = append(skills, s)
		h.skills[name] = s
	}

	// AI skills spend the run's budget, paced like the queen's calls.
	budget := newPacedBudget(&store.RunBudget{
		Store: e.Store, RunID: runID, Role: llm.RoleBee, Purpose: "scan",
		OnUnknownPrice: func(model string) { slog.Warn("no price for model; cost recorded as 0", "model", model) },
	}, run.BudgetUSD, run.CostUSD)
	bctx := aiskill.WithImageFetcher(aiskill.WithBudget(ctx, budget), e.fetchImage)

	if m.Source.Type == "image" {
		err := e.buildRun(bctx, run, m, h)
		if errors.Is(err, errSnooze) {
			return river.JobSnooze(15 * time.Second)
		}
		if err != nil {
			return err
		}
		return e.toVerify(ctx, runID)
	}

	// The queen looks at the reports at checkpoints and may re-broadcast.
	steerCtx, stopSteering := context.WithCancel(ctx)
	steered := make(chan struct{})
	go func() {
		defer close(steered)
		h.steer(steerCtx, run)
	}()

	var wg sync.WaitGroup
	for i := 0; i < m.Bees; i++ {
		bee := fmt.Sprintf("%s/run%d/bee%d", e.host, runID, i+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.bee(bctx, h, bee, skills)
		}()
	}
	wg.Wait()
	stopSteering()
	<-steered
	if err := ctx.Err(); err != nil {
		return err
	}

	counts, err := e.Store.CellCounts(ctx, runID)
	if err != nil {
		return err
	}
	if left := counts[store.CellPending] + counts[store.CellScanning]; left > 0 {
		// Another engine is still working (or a bee died): check back later.
		return river.JobSnooze(15 * time.Second)
	}
	return e.toVerify(ctx, runID)
}

// toVerify ends the scan stage and hands the run to the queen.
func (e *Engine) toVerify(ctx context.Context, runID int64) error {
	counts, err := e.Store.CellCounts(ctx, runID)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, e.Store.Pool, func(tx pgx.Tx) error {
		if err := store.SetRunState(ctx, tx, runID, store.RunVerifying); err != nil {
			return err
		}
		_, err := e.river.InsertTx(ctx, tx, VerifyArgs{RunID: runID}, nil)
		slog.Info("run scanned", "run", runID, "cells", counts)
		if err == nil {
			err = store.AppendLog(ctx, tx, runID, "info",
				fmt.Sprintf("Scan done: %d cells with possible issues, %d clean, %d errors. The queen is verifying.",
					counts[store.CellSuspected], counts[store.CellClean], counts[store.CellError]))
		}
		return err
	})
}

// bee claims cells until none are left. Its skill session keeps one worker
// per container skill for all the cells it claims in this run.
func (e *Engine) bee(ctx context.Context, h *hive, bee string, skills []*skill.Skill) {
	sess := e.Exec.NewSession()
	defer sess.Close()
	for ctx.Err() == nil {
		cell, err := e.Store.ClaimCell(ctx, h.runID, bee)
		if err != nil {
			if ctx.Err() == nil {
				slog.Error("claim cell", "bee", bee, "err", err)
			}
			return
		}
		if cell == nil {
			return
		}
		if err := e.work(ctx, sess, h, bee, cell, skills); err != nil {
			slog.Error("cell failed", "bee", bee, "cell", cell.Key, "err", err)
		}
	}
}

// work runs every skill on one cell under the run's current broadcast,
// sorts the reports (ignore filters, escalations) and stores them.
func (e *Engine) work(ctx context.Context, sess *skill.Session, h *hive, bee string, cell *store.Cell, skills []*skill.Skill) error {
	ctx = store.WithCell(ctx, cell.ID)
	b, err := h.broadcast(ctx)
	if err != nil {
		return e.completeCell(ctx, cell, bee, store.CellError, "reading the queen's broadcast: "+err.Error(), 0, sorted{}, nil)
	}
	version := 0
	if b != nil {
		version = b.Version
	}
	content, err := e.readCell(ctx, cell.Ref)
	if err != nil {
		return e.completeCell(ctx, cell, bee, store.CellError, err.Error(), version, sorted{}, nil)
	}
	ctx = aiskill.WithBroadcast(ctx, b)
	ctx, unsure := aiskill.WithCollector(ctx)

	var findings []skill.Finding
	var runs []store.SkillRun
	var failures []string
	in := skill.Cell{CellID: strconv.FormatInt(cell.ID, 10), Type: cell.Type, Ref: cell.Ref, Context: cell.Context}
	ran := 0
	for _, s := range skills {
		if !s.MatchesPath(in) {
			continue // e.g. the dependency scanner on a source file
		}
		if !runsOnCell(s, cell.Type) {
			continue
		}
		ran++
		start := time.Now()
		out, err := sess.Run(ctx, s, in, content)
		if ctx.Err() != nil {
			// Shutting down: hand the cell back instead of recording a failure.
			rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return e.Store.ReleaseCell(rctx, cell.ID, bee)
		}
		r := store.SkillRun{Skill: s.Name, Bee: bee, Status: "ok", Duration: time.Since(start), Findings: len(out)}
		if err != nil {
			r.Status, r.Error = "error", err.Error()
			if errors.Is(err, skill.ErrTimeout) {
				r.Status = "timeout"
			}
			failures = append(failures, s.Name+": "+err.Error())
		}
		runs = append(runs, r)
		findings = append(findings, out...)
	}
	res := h.sort(ctx, b, in, content, findings, unsure.Items())
	if ctx.Err() != nil {
		rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return e.Store.ReleaseCell(rctx, cell.ID, bee)
	}

	state := store.CellClean
	switch {
	case ran > 0 && len(failures) == ran:
		state = store.CellError
	case res.kept() > 0:
		state = store.CellSuspected
	}
	return e.completeCell(ctx, cell, bee, state, strings.Join(failures, "; "), version, res, runs)
}

// kept counts the reports that go on the board (not dropped by the broadcast).
func (s sorted) kept() int {
	n := 0
	for _, r := range s.reports {
		if r.Dropped == "" {
			n++
		}
	}
	return n
}

func (e *Engine) completeCell(ctx context.Context, cell *store.Cell, bee, state, errText string, version int, res sorted, runs []store.SkillRun) error {
	if err := e.Store.CompleteCell(ctx, cell, bee, state, errText, version, res.reports, res.dismissed, runs); err != nil {
		return err
	}
	who := bee[strings.LastIndex(bee, "/")+1:]
	kept, dropped := res.kept(), len(res.reports)-res.kept()
	switch {
	case state == store.CellError:
		e.Store.Log(ctx, cell.RunID, "warn", fmt.Sprintf("%s could not check %s: %s", who, shortKey(cell.Key), truncate(errText, 200)))
	case kept > 0 || dropped > 0 || res.escalated > 0:
		msg := fmt.Sprintf("%s found %d possible issue%s on %s", who, kept, plural(kept), shortKey(cell.Key))
		var extra []string
		if dropped > 0 {
			extra = append(extra, fmt.Sprintf("%d ignored by broadcast v%d", dropped, version))
		}
		if res.escalated > 0 {
			extra = append(extra, fmt.Sprintf("%d handed up to a stronger brain", res.escalated))
		}
		if len(extra) > 0 {
			msg += " (" + strings.Join(extra, ", ") + ")"
		}
		e.Store.Log(ctx, cell.RunID, "info", msg)
	}
	return nil
}

// shortKey shows a page URL as its path.
func shortKey(key string) string {
	if u, err := url.Parse(key); err == nil && u.Host != "" {
		p := u.EscapedPath()
		if u.RawQuery != "" {
			p += "?" + u.RawQuery
		}
		return p
	}
	return key
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func (e *Engine) readCell(ctx context.Context, ref string) ([]byte, error) {
	rc, err := e.Files.Get(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxCellBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCellBytes {
		return nil, fmt.Errorf("cell content exceeds %d bytes", maxCellBytes)
	}
	return b, nil
}

// ---------- verify ----------

type VerifyArgs struct {
	RunID int64 `json:"run_id"`
}

func (VerifyArgs) Kind() string { return "swarm.verify" }
func (VerifyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type verifyWorker struct {
	river.WorkerDefaults[VerifyArgs]
	e *Engine
}

func (w *verifyWorker) Timeout(*river.Job[VerifyArgs]) time.Duration { return 2 * time.Hour }

func (w *verifyWorker) Work(ctx context.Context, job *river.Job[VerifyArgs]) error {
	return w.e.failOnLastAttempt(job.Attempt, job.MaxAttempts, job.Args.RunID, "verify", w.e.verifyRun(ctx, job.Args.RunID))
}

func (e *Engine) verifyRun(ctx context.Context, runID int64) error {
	run, m, err := e.loadRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.State != store.RunVerifying {
		return nil
	}
	budget := newPacedBudget(&store.RunBudget{
		Store: e.Store, RunID: runID, Role: llm.RoleQueen, Purpose: "verify",
		OnUnknownPrice: func(model string) { slog.Warn("no price for model; cost recorded as 0", "model", model) },
	}, run.BudgetUSD, run.CostUSD)

	// Only cells with unverified findings: a retried job resumes where it stopped.
	cells, err := e.Store.SuspectedCells(ctx, runID)
	if err != nil {
		return err
	}
	// Cells are independent, so several are verified at once; pacedBudget
	// keeps parallel calls inside the run's cap.
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(verifyParallel)
	for _, c := range cells {
		g.Go(func() error { return e.verifyCell(gctx, m, c, budget) })
	}
	if err := g.Wait(); err != nil {
		return err
	}

	slog.Info("run verified", "run", runID, "verified_cells", len(cells))
	return e.finishVerify(ctx, runID, m)
}

// verifyParallel is how many cells the queen verifies at once.
const verifyParallel = 4

// queenTextBytes caps the visible text in a page digest sent to the queen.
const queenTextBytes = 6000

func (e *Engine) verifyCell(ctx context.Context, m *mission.Mission, c store.Cell, budget queen.Budget) error {
	ctx = store.WithCell(ctx, c.ID)
	found, err := e.Store.SuspectedFindings(ctx, c.ID)
	if err != nil {
		return err
	}
	content, err := e.readCell(ctx, c.Ref)
	if err != nil {
		return err
	}
	if c.Type == "page" {
		// The queen judges findings, not markup: a digest of the page (head
		// tags, headings, visible text) is smaller and easier to reason about.
		content = []byte(website.Digest(content, queenTextBytes))
	}
	qf := make([]queen.Finding, len(found))
	for i, f := range found {
		qf[i] = queen.Finding{ID: f.ID, Skill: f.Skill, Severity: f.Severity, Title: f.Title,
			Evidence: f.Evidence, SuggestedFix: f.SuggestedFix, Confidence: f.Confidence}
	}
	verdicts, err := e.Queen.Verify(ctx, m.Verify.Mode, m.Verify.Threshold(),
		queen.Cell{Key: c.Key, Type: c.Type, Content: content, Context: c.Context}, qf, budget)
	if err != nil {
		return err
	}
	if err := e.Store.ApplyVerdicts(ctx, c.ID, verdicts); err != nil {
		return err
	}
	n := map[string]int{}
	by := "rules"
	for _, v := range verdicts {
		n[v.Decision]++
		if strings.HasPrefix(v.By, "queen") {
			by = "queen"
		}
	}
	msg := fmt.Sprintf("%s on %s: %d confirmed", map[string]string{"queen": "Queen", "rules": "Rules"}[by], shortKey(c.Key), n[queen.Confirm])
	if n[queen.Reject] > 0 {
		msg += fmt.Sprintf(", %d rejected as false alarm%s", n[queen.Reject], plural(n[queen.Reject]))
	}
	if n[queen.Merge] > 0 {
		msg += fmt.Sprintf(", %d merged as duplicate%s", n[queen.Merge], plural(n[queen.Merge]))
	}
	e.Store.Log(ctx, c.RunID, "info", msg)
	return nil
}

// ErrNotReady is returned by Report for a run that has not finished.
var ErrNotReady = errors.New("swarm: run not finished")

// Report builds the ranked report of a completed run from the database.
func (e *Engine) Report(ctx context.Context, runID int64) (*report.Report, error) {
	run, m, err := e.loadRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.State != store.RunCompleted {
		return nil, ErrNotReady
	}
	cells, err := e.Store.ListCells(ctx, runID)
	if err != nil {
		return nil, err
	}
	findings, err := e.Store.ListFindings(ctx, runID, "")
	if err != nil {
		return nil, err
	}
	fixes, err := e.Store.ListFixes(ctx, runID, 0)
	if err != nil {
		return nil, err
	}
	return report.Build(run, m.Source.URL, cells, findings, fixes, time.Now()), nil
}

// ReportKey is where a run's report is saved.
func ReportKey(runID int64) string { return fmt.Sprintf("reports/run_%d/report.json", runID) }

func (e *Engine) saveReport(ctx context.Context, runID int64) error {
	r, err := e.Report(ctx, runID)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return e.Files.Put(ctx, ReportKey(runID), bytes.NewReader(b))
}

// runsOnCell: a site cell (sitemap, robots.txt) gets only the skills that
// list its type, and a skill that lists a site cell type runs nowhere else
// unless it also accepts the cell's type.
func runsOnCell(s *skill.Skill, cellType string) bool {
	if mission.IsSiteCell(cellType) {
		return s.Lists(cellType)
	}
	for _, t := range mission.SiteCells {
		if s.Lists(t) {
			return s.Lists(cellType)
		}
	}
	return true
}

// pageFacts: how fast the page answered, the X-Robots-Tag header, and how
// many words its main text has. A re-check refreshes all three.
func pageFacts(p *website.Page) map[string]any {
	// robots_header is always set, so a re-check clears one that was removed.
	return map[string]any{"ttfb_ms": p.TTFBMS, "robots_header": p.RobotsTag, "word_count": len(website.MainWords(p.HTML))}
}

// robotsCell stores robots.txt as a cell, with its text at ref.
func (e *Engine) robotsCell(ctx context.Context, rb *website.Robots, ref string) (store.NewCell, error) {
	if err := e.Files.Put(ctx, ref, bytes.NewReader(rb.Body)); err != nil {
		return store.NewCell{}, err
	}
	cctx, err := jsonRoundTrip(map[string]any{
		"url": rb.URL, "status": rb.Status, "bytes": rb.Bytes, "sitemaps": rb.Sitemaps, "crawl_delay": rb.CrawlDelay,
		"unknown": rb.Unknown, "orphans": rb.Orphans, "blocks_all": rb.BlocksAll, "blocks_googlebot": rb.BlocksGooglebot,
		"blocked_assets": rb.BlockedAssets, "inlinks": 0,
	})
	if err != nil {
		return store.NewCell{}, err
	}
	return store.NewCell{Key: rb.URL, Type: mission.CellRobots, Ref: ref, Context: cctx}, nil
}

// fetchImage downloads an image for the alt-text bee, under the crawler's guard.
func (e *Engine) fetchImage(ctx context.Context, url string) ([]byte, string, error) {
	return website.FetchImage(ctx, url, e.CrawlAllowPrivate, 4<<20)
}
