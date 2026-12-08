package swarm

// Healing (Phase 4):
//
//	heal:  after verify, each cell with confirmed findings gets bandages and
//	       fixes. Actions the mission's policy makes automatic are applied
//	       and re-checked straight away; the rest are proposed and wait.
//	apply: a person approves (or the policy did); the engine applies the
//	       change (or, for a manual fix, the person did) and a bee re-checks
//	       the cell. Healed only if the problem is gone: that is the proof.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"golang.org/x/sync/errgroup"

	"hexilo/connectors/website"
	"hexilo/engine/aiskill"
	"hexilo/engine/fixpack"
	"hexilo/engine/heal"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/report"
	"hexilo/engine/skill"
	"hexilo/engine/store"
)

// heals reports whether a mission heals what it finds.
func heals(m *mission.Mission) bool { return m.Heal != nil || m.Policy != nil }

func policyOf(m *mission.Mission) heal.Policy {
	if m.Policy == nil {
		return heal.Policy{}
	}
	return *m.Policy
}

// finishVerify moves a verified run on: to healing if the mission heals,
// otherwise straight to completed.
func (e *Engine) finishVerify(ctx context.Context, runID int64, m *mission.Mission) error {
	if !heals(m) {
		return e.completeRun(ctx, runID)
	}
	return pgx.BeginFunc(ctx, e.Store.Pool, func(tx pgx.Tx) error {
		if err := store.SetRunState(ctx, tx, runID, store.RunHealing); err != nil {
			return err
		}
		_, err := e.river.InsertTx(ctx, tx, HealArgs{RunID: runID}, nil)
		if err == nil {
			err = store.AppendLog(ctx, tx, runID, "info", "Verified. Fixer bees are preparing bandages and fixes.")
		}
		return err
	})
}

// completeRun marks a run completed, saves its report and logs the outcome.
func (e *Engine) completeRun(ctx context.Context, runID int64) error {
	// The run is complete once its verdicts are in; a report that fails to
	// save is logged and can be rebuilt from the database (GET .../report).
	if err := store.SetRunState(ctx, e.Store.Pool, runID, store.RunCompleted); err != nil {
		return err
	}
	if err := e.saveReport(ctx, runID); err != nil {
		slog.Error("save report", "run", runID, "err", err)
	}
	if sum, err := e.Store.RunSummary(ctx, runID); err == nil {
		msg := fmt.Sprintf("Run complete: %d issues confirmed, %d false alarms rejected.", sum.Findings["confirmed"], sum.Findings["rejected"])
		if n := sum.Fixes[store.FixHealed]; n > 0 {
			msg += fmt.Sprintf(" %d healed automatically.", n)
		}
		if n := sum.Fixes[store.FixProposed]; n > 0 {
			msg += fmt.Sprintf(" %d fix%s waiting for approval.", n, plural2(n, "es"))
		}
		msg += fmt.Sprintf(" LLM cost $%.4f.", sum.LLMCostUSD)
		e.Store.Log(ctx, runID, "info", msg)
	}
	slog.Info("run completed", "run", runID)
	return nil
}

func plural2(n int, suffix string) string {
	if n == 1 {
		return ""
	}
	return suffix
}

// ---------- heal stage ----------

type HealArgs struct {
	RunID int64 `json:"run_id"`
}

func (HealArgs) Kind() string { return "swarm.heal" }
func (HealArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

type healWorker struct {
	river.WorkerDefaults[HealArgs]
	e *Engine
}

func (w *healWorker) Timeout(*river.Job[HealArgs]) time.Duration { return 2 * time.Hour }

func (w *healWorker) Work(ctx context.Context, job *river.Job[HealArgs]) error {
	return w.e.failOnLastAttempt(job.Attempt, job.MaxAttempts, job.Args.RunID, "heal", w.e.healRun(ctx, job.Args.RunID))
}

func (e *Engine) healRun(ctx context.Context, runID int64) error {
	run, m, err := e.loadRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.State != store.RunHealing {
		return nil
	}
	budget := newPacedBudget(&store.RunBudget{
		Store: e.Store, RunID: runID, Role: llm.RoleBee, Purpose: "fix",
		OnUnknownPrice: func(model string) { slog.Warn("no price for model; cost recorded as 0", "model", model) },
	}, run.BudgetUSD, run.CostUSD)

	cells, err := e.Store.IssueCells(ctx, runID)
	if err != nil {
		return err
	}
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(verifyParallel)
	for _, c := range cells {
		g.Go(func() error { return e.healCell(gctx, m, c.ID, budget) })
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return e.completeRun(ctx, runID)
}

// healCell prepares a cell's bandages and fixes. Automatic ones go first
// and are applied at once, so the others are prepared against the content
// they leave behind.
func (e *Engine) healCell(ctx context.Context, m *mission.Mission, cellID int64, budget queen.Budget) error {
	ctx = store.WithCell(ctx, cellID)
	unlock, err := e.lockCell(ctx, cellID)
	if err != nil {
		return err
	}
	defer unlock()

	first, err := e.Store.GetCell(ctx, cellID)
	if err != nil {
		return err
	}
	findings, err := e.Store.ConfirmedFindings(ctx, cellID)
	if err != nil {
		return err
	}
	pol := policyOf(m)
	automatic := func(action string) bool {
		for _, a := range pol.Automatic {
			if strings.EqualFold(strings.TrimSpace(a), action) {
				return true
			}
		}
		return false
	}
	var pages livePages
	prepared, auto := 0, 0
	for pass := 1; pass <= 2; pass++ {
		for _, f := range findings {
			cell, err := e.Store.GetCell(ctx, cellID)
			if err != nil {
				return err
			}
			for _, action := range heal.Plan(heal.Cell{Type: cell.Type}, heal.Finding{Skill: f.Skill, Title: f.Title}) {
				if automatic(action) != (pass == 1) {
					continue
				}
				if done, err := e.Store.HasFix(ctx, f.ID, heal.KindOf(action)); err != nil || done {
					if err != nil {
						return err
					}
					continue
				}
				var prop heal.Proposal
				var change *Change
				var pack *fixpack.Pack
				if heal.InRepo(action) {
					e.Store.Log(ctx, cell.RunID, "info", fmt.Sprintf("Fixer on %s: preparing %q and proving it in the test sandbox", shortKey(cell.Key), action))
					prop, change, err = e.prepareRepoFix(ctx, m, cell, f, action, budget)
				} else {
					var hc heal.Cell
					if hc, err = e.healView(ctx, cell); err == nil {
						prop, err = e.Writer.Prepare(ctx, action, hc, healFinding(f), budget)
					}
					if err == nil && prop.Apply == heal.ApplyManual && prop.Kind == heal.KindFix && packCell(cell.Type) {
						pack, err = e.fixPack(ctx, cell, f, prop, hc, budget, &pages)
					}
				}
				if err != nil {
					return err
				}
				decision := heal.Decide(pol, prop)
				nf := store.NewFix{RunID: cell.RunID, CellID: cell.ID, FindingID: f.ID,
					Kind: prop.Kind, Action: prop.Action, Apply: prop.Apply, Policy: decision,
					Summary: prop.Summary, Before: prop.Before, After: prop.After, PreparedBy: prop.By}
				if change != nil {
					nf.Change = change
				}
				if pack != nil {
					nf.Pack = pack
				}
				id, err := e.Store.InsertFix(ctx, nf)
				if err != nil {
					return err
				}
				if id == 0 {
					continue
				}
				prepared++
				if decision == heal.Automatic {
					auto++
					if _, err := e.Store.ApproveFix(ctx, id, "policy", nil); err != nil {
						return err
					}
					if err := e.applyApproved(ctx, m, cellID); err != nil {
						return err
					}
				}
			}
		}
	}
	state, err := e.Store.RefreshCellState(ctx, cellID)
	if err != nil {
		return err
	}
	if prepared > 0 {
		msg := fmt.Sprintf("Fixer on %s: %d prepared", shortKey(first.Key), prepared)
		if auto > 0 {
			msg += fmt.Sprintf(", %d applied by policy", auto)
		}
		e.Store.Log(ctx, first.RunID, "info", msg+" (now "+strings.ReplaceAll(state, "_", " ")+")")
	}
	return nil
}

func healFinding(f store.Finding) heal.Finding {
	return heal.Finding{ID: f.ID, Skill: f.Skill, Title: f.Title, Evidence: f.Evidence, SuggestedFix: f.SuggestedFix}
}

// healView is what a fixer sees of a cell: text as is, a page as a digest.
func (e *Engine) healView(ctx context.Context, c *store.Cell) (heal.Cell, error) {
	content, err := e.readCell(ctx, c.Ref)
	if err != nil {
		return heal.Cell{}, err
	}
	if c.Type == "page" {
		content = []byte(website.Digest(content, queenTextBytes))
	}
	return heal.Cell{Key: c.Key, Type: c.Type, Content: content, Context: c.Context}, nil
}

// lockCell serialises healing work on one cell across engines.
func (e *Engine) lockCell(ctx context.Context, cellID int64) (func(), error) {
	conn, err := e.Store.Pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	const key = `SELECT %s(hashtextextended('swarm-cell:' || $1::bigint::text, 0))`
	if _, err := conn.Exec(ctx, fmt.Sprintf(key, "pg_advisory_lock"), cellID); err != nil {
		conn.Release()
		return nil, err
	}
	return func() {
		uctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, fmt.Sprintf(key, "pg_advisory_unlock"), cellID); err != nil {
			conn.Conn().Close(uctx) //nolint:errcheck // closing drops the lock
		}
		conn.Release()
	}, nil
}

// ---------- apply ----------

// ApplyArgs applies a cell's approved fixes and re-checks them.
type ApplyArgs struct {
	RunID  int64 `json:"run_id"`
	CellID int64 `json:"cell_id"`
}

func (ApplyArgs) Kind() string                 { return "swarm.apply" }
func (ApplyArgs) InsertOpts() river.InsertOpts { return river.InsertOpts{MaxAttempts: 3} }

type applyWorker struct {
	river.WorkerDefaults[ApplyArgs]
	e *Engine
}

// Timeout: a page re-check may run Lighthouse.
func (w *applyWorker) Timeout(*river.Job[ApplyArgs]) time.Duration { return 30 * time.Minute }

func (w *applyWorker) Work(ctx context.Context, job *river.Job[ApplyArgs]) error {
	_, m, err := w.e.loadRun(ctx, job.Args.RunID)
	if err != nil {
		return err
	}
	unlock, err := w.e.lockCell(ctx, job.Args.CellID)
	if err != nil {
		return err
	}
	defer unlock()
	if err := w.e.applyApproved(ctx, m, job.Args.CellID); err != nil {
		return err
	}
	if _, err := w.e.Store.RefreshCellState(ctx, job.Args.CellID); err != nil {
		return err
	}
	if err := w.e.saveReport(ctx, job.Args.RunID); err != nil && !errors.Is(err, ErrNotReady) {
		slog.Error("save report", "run", job.Args.RunID, "err", err)
	}
	return nil
}

// applyApproved applies and re-checks every approved fix of a cell. The
// caller holds the cell lock. A fix that cannot be applied is marked failed
// with the reason, so nothing stays stuck in "approved".
func (e *Engine) applyApproved(ctx context.Context, m *mission.Mission, cellID int64) error {
	fixes, err := e.Store.ApprovedFixes(ctx, cellID)
	if err != nil {
		return err
	}
	for _, f := range fixes {
		if err := e.applyOne(ctx, m, &f); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			slog.Warn("fix failed", "fix", f.ID, "err", err)
			if _, ferr := e.Store.FailFix(ctx, f.ID, err.Error()); ferr != nil && !errors.Is(ferr, store.ErrConflict) {
				return ferr
			}
			e.Store.Log(ctx, f.RunID, "warn", fmt.Sprintf("Could not apply %q on %s: %s", f.Action, shortKey(f.CellKey), truncate(err.Error(), 200)))
		}
	}
	state, err := e.Store.RefreshCellState(ctx, cellID)
	if err != nil {
		return err
	}
	if state == store.CellHealed {
		// Healed: bandages come off.
		if err := e.Store.LiftBandages(ctx, cellID); err != nil {
			return err
		}
		if err := e.Store.SetCellContent(ctx, cellID, "", map[string]any{"hidden": false}); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) applyOne(ctx context.Context, m *mission.Mission, f *store.Fix) error {
	cell, err := e.Store.GetCell(ctx, f.CellID)
	if err != nil {
		return err
	}
	if f.State == store.FixApproved {
		switch {
		case f.Kind == heal.KindBandage && f.Action == heal.ActRotateSecret:
			// A person replaced the secret where it is issued; nothing to check here.
			if _, err := e.Store.MarkApplied(ctx, f.ID, cell.Ref, cell.Ref); err != nil {
				return err
			}
			e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Bandage on %s: secret rotated (confirmed by you)", shortKey(cell.Key)))
			return nil

		case f.Kind == heal.KindBandage:
			// Hides the section.
			if err := e.Store.SetCellContent(ctx, cell.ID, "", map[string]any{"hidden": true}); err != nil {
				return err
			}
			if _, err := e.Store.MarkApplied(ctx, f.ID, cell.Ref, cell.Ref); err != nil {
				return err
			}
			e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Bandage on %s: %s", shortKey(cell.Key), f.Action))
			return nil

		case f.Apply == heal.ApplyAuto:
			current, err := e.readCell(ctx, cell.Ref)
			if err != nil {
				return err
			}
			if string(current) != f.Before {
				// The content changed since this fix was prepared (another
				// fix landed first): prepare it again.
				ok, err := e.refresh(ctx, f, cell, current)
				if err != nil || !ok {
					return err
				}
			}
			if f.After == "" && f.Action != heal.ActHideSection {
				return heal.ErrNeedsInput
			}
			ref := fmt.Sprintf("cells/run_%d/cell_%d.fix%d.txt", cell.RunID, cell.ID, f.ID)
			if err := e.Files.Put(ctx, ref, strings.NewReader(f.After)); err != nil {
				return err
			}
			if err := e.Store.SetCellContent(ctx, cell.ID, ref, map[string]any{}); err != nil {
				return err
			}
			if _, err := e.Store.MarkApplied(ctx, f.ID, cell.Ref, ref); err != nil {
				return err
			}
			cell.Ref = ref
			e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Applied %q on %s; re-checking", f.Action, shortKey(cell.Key)))
		case f.Apply == heal.ApplyBranch:
			if err := e.applyBranch(ctx, m, f, cell); err != nil {
				return err
			}
		default:
			if cell.Type == "file" {
				// The person changed their repository: read the file from it again.
				if err := e.refreshFile(ctx, m, cell, f.ID); err != nil {
					return err
				}
			}
			e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Re-checking %s after %q was applied by a person", shortKey(cell.Key), f.Action))
		}
	}
	// Approved manual fixes, applied auto fixes: the re-check decides.
	return e.recheck(ctx, m, f, cell)
}

// refresh re-prepares a fix against new content. Rules-made fixes are
// redone and keep their approval; model-written ones go back for approval.
// It reports whether the fix can be applied now.
func (e *Engine) refresh(ctx context.Context, f *store.Fix, cell *store.Cell, current []byte) (bool, error) {
	ctx = store.WithCell(ctx, cell.ID)
	finding, err := e.Store.GetFinding(ctx, f.FindingID)
	if err != nil {
		return false, err
	}
	hc := heal.Cell{Key: cell.Key, Type: cell.Type, Content: current, Context: cell.Context}
	if f.PreparedBy == "rules" && f.DecidedBy != nil && *f.DecidedBy == "policy" {
		prop, err := (*heal.Writer)(nil).Prepare(ctx, f.Action, hc, healFinding(*finding), nil)
		if err != nil {
			return false, err
		}
		if err := e.Store.UpdateFixContent(ctx, f.ID, prop.Before, prop.After); err != nil {
			return false, err
		}
		f.Before, f.After = prop.Before, prop.After
		return true, nil
	}
	run, err := e.Store.GetRun(ctx, f.RunID)
	if err != nil {
		return false, err
	}
	budget := newPacedBudget(&store.RunBudget{Store: e.Store, RunID: f.RunID, Role: llm.RoleBee, Purpose: "fix"}, run.BudgetUSD, run.CostUSD)
	prop, err := e.Writer.Prepare(ctx, f.Action, hc, healFinding(*finding), budget)
	if err != nil {
		return false, err
	}
	if _, err := e.Store.ReproposeFix(ctx, f.ID, prop.Before, prop.After, prop.By,
		"The text changed after this fix was prepared (another fix was applied first), so it was prepared again. Please review it."); err != nil {
		return false, err
	}
	e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Fix %q on %s was prepared again for the changed text; it needs approval", f.Action, shortKey(cell.Key)))
	return false, nil
}

// Proof is the re-check result stored with a fix.
type Proof struct {
	Skill      string    `json:"skill"`
	Target     string    `json:"target"` // what was checked
	CheckedAt  time.Time `json:"checked_at"`
	Passed     bool      `json:"passed"`
	StillFound []string  `json:"still_found,omitempty"` // the same problem, still there
	Evidence   []string  `json:"evidence,omitempty"`
	Other      []string  `json:"other,omitempty"` // other things the skill reports now
}

// recheck runs the finding's skill on the cell as it is now. For a page that
// means loading the live page again.
func (e *Engine) recheck(ctx context.Context, m *mission.Mission, f *store.Fix, cell *store.Cell) error {
	ctx = store.WithCell(ctx, cell.ID)
	finding, err := e.Store.GetFinding(ctx, f.FindingID)
	if err != nil {
		return err
	}
	s, ok := e.Skills.Get(finding.Skill)
	if !ok {
		return fmt.Errorf("skill %q is not installed on this engine", finding.Skill)
	}
	target := "the cell's new content"
	if cell.Type == mission.CellSitemap {
		if err := e.refetchSitemap(ctx, m, cell, f.ID); err != nil {
			return fmt.Errorf("could not read the sitemap again: %w", err)
		}
		target = cell.Key + " (read again)"
	}
	if cell.Type == mission.CellRobots {
		if err := e.refetchRobots(ctx, m, cell, f.ID); err != nil {
			return fmt.Errorf("could not read robots.txt again: %w", err)
		}
		target = cell.Key + " (read again)"
	}
	if cell.Type == "page" {
		// Links are checked again only when what they point at is the
		// problem: at one request a second, checking every link, image and
		// canonical URL would make a re-check slow.
		if err := e.refetch(ctx, m, cell, f.ID, !needsLinkChecks(finding.Skill, finding.Title)); err != nil {
			return fmt.Errorf("could not load the page again: %w", err)
		}
		target = cell.Key + " (loaded again)"
	}
	content, err := e.readCell(ctx, cell.Ref)
	if err != nil {
		return err
	}
	if run, err := e.Store.GetRun(ctx, f.RunID); err == nil {
		// AI skills (access-control) spend the run's budget on a re-check too.
		ctx = aiskill.WithBudget(ctx, newPacedBudget(&store.RunBudget{Store: e.Store, RunID: f.RunID, Role: llm.RoleBee, Purpose: "recheck"},
			run.BudgetUSD, run.CostUSD))
	}
	ctx = aiskill.WithImageFetcher(ctx, e.fetchImage)
	if cell.Type == "file" {
		target = cell.Key + " as changed by the fix"
	}
	start := time.Now()
	out, err := e.Exec.Run(ctx, s, skill.Cell{CellID: strconv.FormatInt(cell.ID, 10), Type: cell.Type, Ref: cell.Ref, Context: cell.Context}, content)
	run := store.SkillRun{Skill: s.Name, Bee: e.host + "/recheck", Status: "ok", Duration: time.Since(start), Findings: len(out)}
	if err != nil {
		run.Status, run.Error = "error", err.Error()
	}
	if rerr := e.Store.RecordSkillRun(ctx, cell, run); rerr != nil {
		slog.Warn("record re-check", "err", rerr)
	}
	if err != nil {
		return fmt.Errorf("the re-check could not run: %w", err)
	}

	proof := Proof{Skill: s.Name, Target: target, CheckedAt: time.Now().UTC()}
	want := report.NormTitle(finding.Title)
	for _, o := range out {
		if report.NormTitle(o.Title) == want {
			proof.StillFound = append(proof.StillFound, o.Title)
			proof.Evidence = append(proof.Evidence, o.Evidence...)
		} else {
			proof.Other = append(proof.Other, o.Title)
		}
	}
	proof.Passed = len(proof.StillFound) == 0
	errText := ""
	if !proof.Passed {
		errText = "The re-check still finds: " + strings.Join(proof.StillFound, "; ")
	}
	if _, err := e.Store.MarkChecked(ctx, f.ID, proof.Passed, proof, errText); err != nil {
		return err
	}
	if proof.Passed {
		e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Healed %s: %s re-checked clean (%s)", shortKey(cell.Key), s.Name, f.Action))
	} else {
		e.Store.Log(ctx, f.RunID, "warn", fmt.Sprintf("Not healed yet on %s: %s", shortKey(cell.Key), truncate(errText, 200)))
	}
	return nil
}

// refetch loads a page cell again (the same rules as the crawl: allowlist,
// robots.txt, private addresses) and points the cell at the new copy.
func (e *Engine) refetch(ctx context.Context, m *mission.Mission, cell *store.Cell, fixID int64, skipLinks bool) error {
	if err := e.hostAllowed(cell.Key); err != nil {
		return err
	}
	cfg := website.Config{
		StartURL:      cell.Key,
		MaxPages:      1,
		MaxDepth:      0,
		RatePerSecond: m.Source.RatePerSecond,
		CheckExternal: m.Source.CheckExternal == nil || *m.Source.CheckExternal,
		MaxLinkChecks: m.Source.MaxLinkChecks,
		SkipLinks:     skipLinks,
		SkipSitemap:   true,
		AllowPrivate:  e.CrawlAllowPrivate,
		Render:        m.Source.Render,
		Renderer:      e.Renderer,
	}
	res, err := website.Crawl(ctx, cfg)
	if err != nil {
		return err
	}
	if len(res.Pages) == 0 {
		return errors.New("the page was not fetched (robots.txt may forbid it)")
	}
	p := res.Pages[0]
	if p.Status < 200 || p.Status > 299 {
		return fmt.Errorf("the page answered HTTP %d", p.Status)
	}
	ref := fmt.Sprintf("pages/run_%d/cell_%d.check%d.html", cell.RunID, cell.ID, fixID)
	if err := e.Files.Put(ctx, ref, bytes.NewReader(p.HTML)); err != nil {
		return err
	}
	fields := map[string]any{
		"status": p.Status, "fetch_ms": p.FetchMS, "bytes": len(p.HTML), "title": p.Title, "rendered": p.Rendered,
	}
	for k, v := range pageFacts(p) {
		fields[k] = v
	}
	if _, had := cell.Context["tls"]; had && res.TLS != nil {
		fields["tls"] = res.TLS
	}
	if !skipLinks {
		for k, v := range linkFields(p) {
			fields[k] = v
		}
	}
	patch, err := jsonRoundTrip(fields)
	if err != nil {
		return err
	}
	if err := e.Store.SetCellContent(ctx, cell.ID, ref, patch); err != nil {
		return err
	}
	cell.Ref = ref
	for k, v := range patch {
		cell.Context[k] = v
	}
	return nil
}

// refetchSitemap reads the site's sitemaps again, checks the URLs they
// list, and points the cell at the new result.
func (e *Engine) refetchSitemap(ctx context.Context, m *mission.Mission, cell *store.Cell, fixID int64) error {
	if err := e.hostAllowed(cell.Key); err != nil {
		return err
	}
	sm, err := website.ReadSitemap(ctx, website.Config{
		StartURL:      cell.Key,
		RatePerSecond: m.Source.RatePerSecond,
		AllowPrivate:  e.CrawlAllowPrivate,
	})
	if err != nil {
		return err
	}
	c, err := e.sitemapCell(ctx, cell.RunID, sm, fmt.Sprintf("sitemaps/run_%d/cell_%d.check%d.xml", cell.RunID, cell.ID, fixID))
	if err != nil {
		return err
	}
	if err := e.Store.SetCellContent(ctx, cell.ID, c.Ref, c.Context); err != nil {
		return err
	}
	cell.Ref = c.Ref
	for k, v := range c.Context {
		cell.Context[k] = v
	}
	return nil
}

// refetchRobots reads robots.txt again, with the start page for its
// stylesheets and scripts, and points the cell at the new result.
func (e *Engine) refetchRobots(ctx context.Context, m *mission.Mission, cell *store.Cell, fixID int64) error {
	if err := e.hostAllowed(cell.Key); err != nil {
		return err
	}
	u, err := url.Parse(cell.Key)
	if err != nil {
		return err
	}
	res, err := website.Crawl(ctx, website.Config{
		StartURL: u.Scheme + "://" + u.Host + "/", MaxPages: 1, RatePerSecond: m.Source.RatePerSecond,
		SkipLinks: true, SkipSitemap: true, AllowPrivate: e.CrawlAllowPrivate, Render: website.RenderNever,
	})
	if err != nil {
		return err
	}
	if res.Robots == nil {
		return errors.New("robots.txt was not read")
	}
	c, err := e.robotsCell(ctx, res.Robots, fmt.Sprintf("sitemaps/run_%d/cell_%d.check%d.txt", cell.RunID, cell.ID, fixID))
	if err != nil {
		return err
	}
	if err := e.Store.SetCellContent(ctx, cell.ID, c.Ref, c.Context); err != nil {
		return err
	}
	cell.Ref = c.Ref
	for k, v := range c.Context {
		cell.Context[k] = v
	}
	return nil
}

// needsLinkChecks reports whether re-checking a finding needs the page's
// links, images or canonical URL checked again.
func needsLinkChecks(skillName, title string) bool {
	switch skillName {
	case "broken-links", "redirect-chains", "images":
		return true
	case "seo-tags":
		return strings.Contains(strings.ToLower(title), "canonical")
	}
	return false
}
