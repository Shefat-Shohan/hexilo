package swarm

// The swarm's brain during a run: the queen's broadcast that every bee reads
// on each claim, the escalation ladder (rule tool -> bee model -> queen), and
// the queen's steering at checkpoints of the scan.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"hexilo/engine/aiskill"
	"hexilo/engine/broadcast"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
	"hexilo/engine/store"
)

// hive is one scan of one run, shared by its bees.
type hive struct {
	e      *Engine
	runID  int64
	m      *mission.Mission
	skills map[string]*skill.Skill
	// queenBudget pays for the queen's calls (escalations, steering), so her
	// spend is recorded under the queen's role.
	queenBudget queen.Budget

	mu     sync.Mutex
	cached *broadcast.Broadcast
}

// broadcast returns the run's current broadcast (nil if it has none). A new
// version is read once and then served from the cache.
func (h *hive) broadcast(ctx context.Context) (*broadcast.Broadcast, error) {
	v, err := h.e.Store.BroadcastVersion(ctx, h.runID)
	if err != nil || v == 0 {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cached != nil && h.cached.Version == v {
		return h.cached, nil
	}
	row, err := h.e.Store.GetBroadcast(ctx, h.runID, v)
	if err != nil {
		return nil, err
	}
	h.cached = &row.Broadcast
	return h.cached, nil
}

func (e *Engine) provider() llm.Provider {
	if e.Queen == nil {
		return nil
	}
	return e.Queen.Provider
}

// queenBudget is the run's budget for the queen's calls with a purpose.
func (e *Engine) queenBudget(run *store.Run, purpose string) queen.Budget {
	return newPacedBudget(&store.RunBudget{
		Store: e.Store, RunID: run.ID, Role: llm.RoleQueen, Purpose: purpose,
		OnUnknownPrice: func(model string) { slog.Warn("no price for model; cost recorded as 0", "model", model) },
	}, run.BudgetUSD, run.CostUSD)
}

// ---------- sorting a cell's reports ----------

// sorted is what a cell's raw skill output becomes.
type sorted struct {
	reports   []store.Report
	dismissed []store.Escalation // escalations with no report on the board
	escalated int
}

// sort applies the broadcast to a cell's reports: drops what it ignores,
// hands low-confidence rule reports up the ladder, and lets the queen redo
// the cells a model bee was unsure about.
func (h *hive) sort(ctx context.Context, b *broadcast.Broadcast, in skill.Cell, content []byte, findings []skill.Finding, unsure []aiskill.Unsure) sorted {
	var out sorted
	for _, f := range findings {
		if drop := b.Drops(broadcast.Report{Skill: f.Skill, Title: f.Title, Severity: f.Severity}); drop != nil {
			out.reports = append(out.reports, store.Report{Finding: f, Dropped: drop.Describe()})
			continue
		}
		s := h.skills[f.Skill]
		if s == nil || s.Brain() != "rule" || !b.Escalates(f.Confidence) {
			out.reports = append(out.reports, store.Report{Finding: f})
			continue
		}
		out.escalated++
		esc, conf := h.judge(ctx, in, content, f, fmt.Sprintf("the %s rule reported it with confidence %.2f, below the broadcast's %.2f",
			f.Skill, f.Confidence, b.EscalateBelow))
		switch esc.State {
		case store.EscDismissed:
			out.dismissed = append(out.dismissed, esc)
		case store.EscReported:
			f.Confidence = conf
			out.reports = append(out.reports, store.Report{Finding: f, Escalation: &esc})
		default: // unresolved: kept as it was, for the queen's verification
			out.reports = append(out.reports, store.Report{Finding: f, Escalation: &esc})
		}
	}
	for _, u := range unsure {
		out.escalated++
		reports, esc := h.redo(ctx, b, in, content, u)
		out.reports = append(out.reports, reports...)
		if esc != nil {
			out.dismissed = append(out.dismissed, *esc)
		}
	}
	return out
}

// judge hands one uncertain rule report to the bee model, then to the queen
// if the bee model cannot tell either. It returns the escalation and the
// confidence of the brain that decided.
func (h *hive) judge(ctx context.Context, in skill.Cell, content []byte, f skill.Finding, why string) (store.Escalation, float64) {
	esc := store.Escalation{Skill: f.Skill, FromBrain: "rule", Reason: why, Finding: &f}
	p := h.e.provider()
	v, err := aiskill.Judge(ctx, p, llm.RoleBee, in, content, f, why)
	if err == nil && v.Decision == aiskill.DecideUnsure {
		bee := v
		v, err = aiskill.Judge(h.queenCtx(ctx), p, llm.RoleQueen, in, content, f,
			why+"; the bee model could not decide either: "+bee.Reason)
	}
	if err != nil {
		esc.State, esc.DecidedBy, esc.DecisionReason = store.EscUnresolved, "rules", noBrain(err)
		return esc, f.Confidence
	}
	esc.DecidedBy, esc.DecisionReason = v.By, v.Reason
	switch v.Decision {
	case aiskill.DecideReport:
		esc.State = store.EscReported
	case aiskill.DecideDismiss:
		esc.State = store.EscDismissed
	default:
		esc.State = store.EscUnresolved
	}
	return esc, v.Confidence
}

// redo has the queen do a model bee's job on a cell the bee was unsure about.
func (h *hive) redo(ctx context.Context, b *broadcast.Broadcast, in skill.Cell, content []byte, u aiskill.Unsure) ([]store.Report, *store.Escalation) {
	esc := store.Escalation{Skill: u.Skill, FromBrain: "bee", Reason: u.Reason}
	s := h.skills[u.Skill]
	if s == nil {
		esc.State, esc.DecidedBy, esc.DecisionReason = store.EscUnresolved, "rules", "the skill is not loaded"
		return nil, &esc
	}
	res, err := aiskill.RunRoleCard(h.queenCtx(ctx), h.e.provider(), llm.RoleQueen, s, in, content)
	if err != nil {
		esc.State, esc.DecidedBy, esc.DecisionReason = store.EscUnresolved, "rules", noBrain(err)
		return nil, &esc
	}
	findings, err := skill.Normalize(s.Name, res.Findings)
	if err != nil {
		esc.State, esc.DecidedBy, esc.DecisionReason = store.EscUnresolved, "queen:"+res.Model, err.Error()
		return nil, &esc
	}
	esc.DecidedBy = "queen:" + res.Model
	if len(findings) == 0 {
		esc.State, esc.DecisionReason = store.EscDismissed, "the queen looked at the cell and found nothing to report"
		if res.Unsure {
			esc.State, esc.DecisionReason = store.EscUnresolved, "the queen could not decide either: "+res.Reason
		}
		return nil, &esc
	}
	esc.State, esc.DecisionReason = store.EscReported, "the queen did the bee's job on this cell"
	var reports []store.Report
	for _, f := range findings {
		if drop := b.Drops(broadcast.Report{Skill: f.Skill, Title: f.Title, Severity: f.Severity}); drop != nil {
			reports = append(reports, store.Report{Finding: f, Dropped: drop.Describe()})
			continue
		}
		e := esc
		e.Finding = &f
		reports = append(reports, store.Report{Finding: f, Escalation: &e})
	}
	return reports, nil
}

// queenCtx is ctx (with its broadcast) paying from the queen's budget.
func (h *hive) queenCtx(ctx context.Context) context.Context {
	return aiskill.WithBudget(ctx, h.queenBudget)
}

func noBrain(err error) string {
	switch {
	case errors.Is(err, aiskill.ErrNoModel):
		return "no model is configured, so it is kept for the queen's verification"
	case errors.Is(err, aiskill.ErrBudgetSpent):
		return "the run's LLM budget is spent, so it is kept for the queen's verification"
	}
	return "the stronger brain failed: " + truncate(err.Error(), 200)
}

// ---------- the first broadcast ----------

// firstBroadcast writes version 1 of a run's broadcast after the hive is
// mapped: the mission's seed, which the queen completes when there is a model.
func (e *Engine) firstBroadcast(ctx context.Context, run *store.Run, m *mission.Mission, cells int) error {
	if v, err := e.Store.BroadcastVersion(ctx, run.ID); err != nil || v > 0 {
		return err
	}
	seed := broadcast.Broadcast{}
	if m.Broadcast != nil {
		seed = *m.Broadcast
		seed.Rules = slices.Clone(seed.Rules)
		seed.Priorities = slices.Clone(seed.Priorities)
		seed.Ignore = slices.Clone(seed.Ignore)
	}
	if seed.Goal == "" {
		seed.Goal = m.Description
	}
	if seed.Goal == "" {
		seed.Goal = "Find real problems in every cell with the mission's skills: " + strings.Join(m.Skills, ", ")
	}
	author, reason := "mission", "the mission's instructions"
	if p := e.provider(); p != nil {
		qctx := aiskill.WithBudget(ctx, e.queenBudget(run, "broadcast"))
		var out struct {
			Goal          string   `json:"goal"`
			Rules         []string `json:"rules"`
			Priorities    []string `json:"priorities"`
			EscalateBelow float64  `json:"escalate_below"`
		}
		model, err := aiskill.Ask(qctx, p, llm.RoleQueen, firstSystem, e.missionBrief(m, cells, &seed), firstSchema, 12000, &out)
		if err != nil {
			slog.Warn("queen could not write the first broadcast; using the mission's", "run", run.ID, "err", err)
		} else {
			if m.Broadcast == nil || m.Broadcast.Goal == "" {
				seed.Goal = out.Goal
			}
			seed.Rules = append(seed.Rules, out.Rules...)
			if len(seed.Priorities) == 0 {
				seed.Priorities = out.Priorities
			}
			if seed.EscalateBelow == 0 {
				seed.EscalateBelow = min(max(out.EscalateBelow, 0), 0.8)
			}
			seed.Goal, seed.Rules, seed.Priorities = broadcast.Clip(seed.Goal, seed.Rules, seed.Priorities)
			author, reason = "queen:"+model, "the queen read the mission and the hive"
		}
	}
	_, err := e.Store.AddBroadcast(ctx, run.ID, seed, author, reason)
	return err
}

func (e *Engine) missionBrief(m *mission.Mission, cells int, b *broadcast.Broadcast) string {
	var w strings.Builder
	fmt.Fprintf(&w, "Mission %q: %s\nThe hive has %d cells of type %q.\nBees and their skills:\n", m.Name, m.Description, cells, m.Cell)
	for _, name := range m.Skills {
		if s, ok := e.Skills.Get(name); ok {
			fmt.Fprintf(&w, "- %s (%s brain): %s\n", s.Name, s.Brain(), s.Description)
		}
	}
	if b != nil {
		w.WriteString("\nThe broadcast so far (keep what it says):\n")
		bb := *b
		if bb.Version == 0 {
			bb.Version = 1
		}
		w.WriteString(bb.Text())
		if bb.EscalateBelow > 0 {
			fmt.Fprintf(&w, "Reports with a confidence below %.2f go to a stronger brain.\n", bb.EscalateBelow)
		}
	}
	return w.String()
}

const firstSystem = `You are the queen of a swarm of checkers. Bees each do one small job on one cell of the hive; rule bees are tools that cannot read instructions, model bees read your broadcast.
Write the broadcast every bee works under for this mission:
- goal: one or two sentences, what this run is for.
- rules: a few short, concrete rules that make the bees' reports more useful for this mission (what counts as a problem, what to leave alone). Do not repeat a rule the broadcast already has. No more than 6.
- priorities: the kinds of problems that matter most, most important first.
- escalate_below: reports from rule bees with a lower confidence go to a stronger brain before they are reported. 0 turns it off; 0.5 is a sensible start.
Write in English.`

var firstSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"goal", "rules", "priorities", "escalate_below"},
	"properties": map[string]any{
		"goal":           map[string]any{"type": "string"},
		"rules":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"priorities":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"escalate_below": map[string]any{"type": "number"},
	},
}

// ---------- steering ----------

// checkpoints are the shares of the hive done at which the queen looks at the
// reports so far and may re-broadcast.
var checkpoints = []float64{0.3, 0.6}

// steer watches the scan and has the queen steer at each checkpoint. It
// returns when ctx ends (the scan is over).
func (h *hive) steer(ctx context.Context, run *store.Run) {
	if h.e.provider() == nil {
		return
	}
	next := 0
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for next < len(checkpoints) {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		counts, err := h.e.Store.CellCounts(ctx, h.runID)
		if err != nil {
			continue
		}
		total, left := 0, counts[store.CellPending]+counts[store.CellScanning]
		for _, n := range counts {
			total += n
		}
		if total < 10 {
			return // too small to steer
		}
		done := float64(total-left) / float64(total)
		if done < checkpoints[next] {
			continue
		}
		for next < len(checkpoints) && done >= checkpoints[next] {
			next++
		}
		if left == 0 {
			return
		}
		if err := h.steerOnce(ctx, run, total-left, total); err != nil && ctx.Err() == nil {
			slog.Warn("queen steering failed", "run", h.runID, "err", err)
		}
	}
}

func (h *hive) steerOnce(ctx context.Context, run *store.Run, done, total int) error {
	b, err := h.broadcast(ctx)
	if err != nil || b == nil {
		return err
	}
	reports, err := h.e.Store.ReportCounts(ctx, h.runID, 30)
	if err != nil {
		return err
	}
	esc, err := h.e.Store.EscalationCounts(ctx, h.runID)
	if err != nil {
		return err
	}
	rj, _ := json.Marshal(reports)
	prompt := fmt.Sprintf("%s\n%d of %d cells are done.\nReports so far, by skill and title (cells = how many cells have it, dropped = how many the broadcast already ignores):\n%s\nEscalations so far: %v\n",
		h.e.missionBrief(h.m, total, b), done, total, rj, esc)
	var out struct {
		Change        bool               `json:"change"`
		Reason        string             `json:"reason"`
		AddRules      []string           `json:"add_rules"`
		RemoveRules   []string           `json:"remove_rules"`
		Priorities    []string           `json:"priorities"`
		EscalateBelow float64            `json:"escalate_below"`
		AddIgnore     []broadcast.Filter `json:"add_ignore"`
	}
	model, err := aiskill.Ask(aiskill.WithBudget(ctx, h.queenBudget), h.e.provider(), llm.RoleQueen,
		steerSystem, prompt, steerSchema, 12000, &out)
	if err != nil {
		return err
	}
	pct := done * 100 / total
	if !out.Change {
		h.e.Store.Log(ctx, h.runID, "info", fmt.Sprintf("The queen checked the reports at %d%%: no change to the broadcast", pct))
		return nil
	}
	_, out.AddRules, out.Priorities = broadcast.Clip("", out.AddRules, out.Priorities)
	c := broadcast.Change{AddRules: out.AddRules, RemoveRules: out.RemoveRules, Priorities: out.Priorities,
		AddIgnore: safeFilters(out.AddIgnore), Reason: strings.TrimSpace(out.Reason)}
	if out.EscalateBelow >= 0 && out.EscalateBelow != b.EscalateBelow {
		v := min(out.EscalateBelow, 0.8)
		c.EscalateBelow = &v
	}
	if c.Empty() {
		return nil
	}
	c.Reason = fmt.Sprintf("at %d%%, %s", pct, c.Reason)
	_, err = h.e.Store.ChangeBroadcast(ctx, h.runID, c, "queen:"+model)
	return err
}

// safeFilters keeps the queen from silencing serious reports on her own:
// every filter she adds must name a report title or a severity, and never
// drops high or critical reports.
func safeFilters(in []broadcast.Filter) []broadcast.Filter {
	var out []broadcast.Filter
	for _, f := range in {
		f.TitleContains = strings.TrimSpace(f.TitleContains)
		f.BelowSeverity = strings.ToLower(strings.TrimSpace(f.BelowSeverity))
		if f.TitleContains == "" && f.BelowSeverity == "" {
			continue
		}
		if f.BelowSeverity == "" || f.BelowSeverity == "critical" {
			f.BelowSeverity = "high"
		}
		out = append(out, f)
	}
	return out
}

const steerSystem = `You are the queen of a swarm of checkers, part way through a scan. You see the counts of what the bees reported so far and your current broadcast.
Decide whether the broadcast should change for the rest of the scan. Change it only for a clear reason, for example:
- one kind of report shows up on most cells with low confidence, which is noise a person would not want (ignore it, or ask bees to report it only when it matters);
- the bees miss what the mission is for (add a rule);
- too many or too few reports are handed up to a stronger brain (move escalate_below).
Never ignore high or critical problems. When nothing needs to change, set "change" to false.
Fields: reason (one sentence a person reads in the log), add_rules, remove_rules (exact text of current rules), priorities (empty to keep them), escalate_below (-1 to keep it), add_ignore (filters: skill, title_contains, below_severity, reason; use "" for a field you do not set).`

var steerSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"change", "reason", "add_rules", "remove_rules", "priorities", "escalate_below", "add_ignore"},
	"properties": map[string]any{
		"change":         map[string]any{"type": "boolean"},
		"reason":         map[string]any{"type": "string"},
		"add_rules":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"remove_rules":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"priorities":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"escalate_below": map[string]any{"type": "number"},
		"add_ignore":     map[string]any{"type": "array", "items": filterSchema},
	},
}

var filterSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"skill", "title_contains", "below_severity", "reason"},
	"properties": map[string]any{
		"skill":          map[string]any{"type": "string"},
		"title_contains": map[string]any{"type": "string"},
		"below_severity": map[string]any{"type": "string", "enum": append([]string{""}, skill.Severities...)},
		"reason":         map[string]any{"type": "string"},
	},
}
