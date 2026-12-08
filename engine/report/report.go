// Package report turns a finished run's confirmed findings into a ranked fix
// list and a per-cell view. It is pure: callers load the rows, Build ranks them.
//
// Ranking: the same problem on many pages is one fix. Findings are grouped by
// skill and title (digits ignored, so "Title is too long (88 characters)" and
// "(72 characters)" group together), then sorted by severity, then by how many
// cells have it, then by total demand (how much the site links to those pages).
package report

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode"

	"hexilo/engine/fixpack"
	"hexilo/engine/store"
)

// Version of the report format.
const Version = 1

type Report struct {
	Version     int       `json:"version"`
	RunID       int64     `json:"run_id"`
	Mission     string    `json:"mission"`
	Target      string    `json:"target,omitempty"` // website: start URL
	State       string    `json:"state"`
	GeneratedAt time.Time `json:"generated_at"`
	CostUSD     float64   `json:"cost_usd"`
	BudgetUSD   float64   `json:"budget_usd"`
	// BudgetExhausted means some findings were verified by rules only.
	BudgetExhausted bool `json:"budget_exhausted"`

	Summary Summary   `json:"summary"`
	FixList []FixItem `json:"fix_list"`
	Cells   []CellRep `json:"cells"`
}

type Summary struct {
	Cells          int            `json:"cells"`
	CellsWithIssue int            `json:"cells_with_issues"`
	CellErrors     int            `json:"cell_errors"`
	Confirmed      int            `json:"confirmed"`
	Rejected       int            `json:"rejected"`
	Merged         int            `json:"merged"`
	BySeverity     map[string]int `json:"by_severity"`
	Fixes          int            `json:"fixes"`
	FixPacks       int            `json:"fix_packs"`       // fixes with a fix pack
	FixPacksReady  int            `json:"fix_packs_ready"` // ...that hold something ready to use (HTML, files, rules, a message)
	Healing        Healing        `json:"healing"`
}

// Healing counts the run's fixes (not bandages) by outcome.
type Healing struct {
	Healed      int `json:"healed"`
	Waiting     int `json:"waiting"`     // proposed, waiting for approval
	InProgress  int `json:"in_progress"` // approved or applied, re-check pending
	Failed      int `json:"failed"`      // the re-check still found the problem
	Declined    int `json:"declined"`
	CellsHealed int `json:"cells_healed"`
	Bandaged    int `json:"bandaged"` // bandages on now
}

// FixRef is the state of a finding's fix or bandage.
type FixRef struct {
	ID      int64         `json:"id"`
	Action  string        `json:"action"`
	Apply   string        `json:"apply"`
	State   string        `json:"state"`
	Summary string        `json:"summary"`
	Pack    *fixpack.Pack `json:"pack,omitempty"` // website fixes
}

// FixItem is one problem to fix, wherever it occurs.
type FixItem struct {
	Rank         int          `json:"rank"`
	Skill        string       `json:"skill"`
	Severity     string       `json:"severity"`
	Title        string       `json:"title"`
	SuggestedFix string       `json:"suggested_fix"`
	CellCount    int          `json:"cell_count"`
	Healed       int          `json:"healed"` // occurrences healed
	Demand       float64      `json:"demand"`
	Occurrences  []Occurrence `json:"occurrences"`
}

type Occurrence struct {
	Cell      string   `json:"cell"`
	FindingID int64    `json:"finding_id"`
	Title     string   `json:"title"`
	Evidence  []string `json:"evidence"`
	Fix       *FixRef  `json:"fix,omitempty"`
}

// CellRep lists one cell's confirmed findings (only cells that have any).
type CellRep struct {
	Key      string        `json:"key"`
	State    string        `json:"state"`
	Status   any           `json:"status,omitempty"`
	Demand   float64       `json:"demand"`
	Worst    string        `json:"worst_severity"`
	Findings []CellFinding `json:"findings"`
}

type CellFinding struct {
	ID           int64    `json:"id"`
	Skill        string   `json:"skill"`
	Severity     string   `json:"severity"`
	Title        string   `json:"title"`
	Confidence   float64  `json:"confidence"`
	Evidence     []string `json:"evidence"`
	SuggestedFix string   `json:"suggested_fix"`
	VerifiedBy   string   `json:"verified_by,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Fix          *FixRef  `json:"fix,omitempty"`
	Bandage      *FixRef  `json:"bandage,omitempty"`
}

var sevRank = map[string]int{"info": 0, "low": 1, "medium": 2, "high": 3, "critical": 4}

// Build ranks the run's findings. findings may include every state; only
// confirmed ones are reported, the rest are counted. fixes adds each
// finding's healing state (nil before Phase 4 or for missions that don't heal).
func Build(run *store.Run, target string, cells []store.Cell, findings []store.Finding, fixes []store.Fix, now time.Time) *Report {
	r := &Report{
		Version: Version, RunID: run.ID, Mission: run.MissionName, Target: target, State: run.State,
		GeneratedAt: now.UTC(), CostUSD: run.CostUSD, BudgetUSD: run.BudgetUSD, BudgetExhausted: run.BudgetExhausted,
		Summary: Summary{Cells: len(cells), BySeverity: map[string]int{}},
		FixList: []FixItem{}, Cells: []CellRep{},
	}
	byID := make(map[int64]*store.Cell, len(cells))
	for i := range cells {
		byID[cells[i].ID] = &cells[i]
		switch cells[i].State {
		case "error":
			r.Summary.CellErrors++
		case "healed":
			r.Summary.Healing.CellsHealed++
		}
	}
	fixOf, bandageOf := map[int64]*FixRef{}, map[int64]*FixRef{}
	for _, x := range fixes {
		ref := &FixRef{ID: x.ID, Action: x.Action, Apply: x.Apply, State: x.State, Summary: x.Summary}
		if len(x.Pack) > 0 {
			var p fixpack.Pack
			if json.Unmarshal(x.Pack, &p) == nil {
				ref.Pack = &p
				r.Summary.FixPacks++
				if p.Ready() {
					r.Summary.FixPacksReady++
				}
			}
		}
		if x.Kind == "bandage" {
			bandageOf[x.FindingID] = ref
			if x.State == "applied" {
				r.Summary.Healing.Bandaged++
			}
			continue
		}
		fixOf[x.FindingID] = ref
		switch x.State {
		case "healed":
			r.Summary.Healing.Healed++
		case "proposed":
			r.Summary.Healing.Waiting++
		case "approved", "applied":
			r.Summary.Healing.InProgress++
		case "failed":
			r.Summary.Healing.Failed++
		case "declined":
			r.Summary.Healing.Declined++
		}
	}

	type group struct {
		item   *FixItem
		titles map[string]int
		cells  map[int64]bool
	}
	groups := map[string]*group{}
	var order []string
	perCell := map[int64]*CellRep{}

	for _, f := range findings {
		switch f.State {
		case "rejected":
			r.Summary.Rejected++
			continue
		case "merged":
			r.Summary.Merged++
			continue
		case "confirmed":
		default:
			continue
		}
		c := byID[f.CellID]
		if c == nil {
			continue
		}
		r.Summary.Confirmed++
		r.Summary.BySeverity[f.Severity]++

		key := f.Skill + "|" + NormTitle(f.Title)
		g := groups[key]
		if g == nil {
			g = &group{item: &FixItem{Skill: f.Skill, Severity: f.Severity, SuggestedFix: f.SuggestedFix},
				titles: map[string]int{}, cells: map[int64]bool{}}
			groups[key] = g
			order = append(order, key)
		}
		if sevRank[f.Severity] > sevRank[g.item.Severity] {
			g.item.Severity = f.Severity
			g.item.SuggestedFix = f.SuggestedFix
		}
		if g.item.SuggestedFix == "" {
			g.item.SuggestedFix = f.SuggestedFix
		}
		g.titles[f.Title]++
		if !g.cells[c.ID] {
			g.cells[c.ID] = true
			g.item.Demand += c.Demand
		}
		g.item.Occurrences = append(g.item.Occurrences, Occurrence{Cell: c.Key, FindingID: f.ID, Title: f.Title, Evidence: nonNil(f.Evidence), Fix: fixOf[f.ID]})
		if fx := fixOf[f.ID]; fx != nil && fx.State == "healed" {
			g.item.Healed++
		}

		cr := perCell[c.ID]
		if cr == nil {
			cr = &CellRep{Key: c.Key, State: c.State, Status: c.Context["status"], Demand: c.Demand, Worst: f.Severity}
			perCell[c.ID] = cr
		}
		if sevRank[f.Severity] > sevRank[cr.Worst] {
			cr.Worst = f.Severity
		}
		cf := CellFinding{ID: f.ID, Skill: f.Skill, Severity: f.Severity, Title: f.Title, Confidence: f.Confidence,
			Evidence: nonNil(f.Evidence), SuggestedFix: f.SuggestedFix, Fix: fixOf[f.ID], Bandage: bandageOf[f.ID]}
		if f.VerifiedBy != nil {
			cf.VerifiedBy = *f.VerifiedBy
		}
		if f.VerdictReason != nil {
			cf.Reason = *f.VerdictReason
		}
		cr.Findings = append(cr.Findings, cf)
	}

	for _, k := range order {
		g := groups[k]
		g.item.CellCount = len(g.cells)
		g.item.Title = groupTitle(g.titles)
		sort.SliceStable(g.item.Occurrences, func(i, j int) bool { return g.item.Occurrences[i].Cell < g.item.Occurrences[j].Cell })
		r.FixList = append(r.FixList, *g.item)
	}
	sort.SliceStable(r.FixList, func(i, j int) bool {
		a, b := r.FixList[i], r.FixList[j]
		if sevRank[a.Severity] != sevRank[b.Severity] {
			return sevRank[a.Severity] > sevRank[b.Severity]
		}
		if a.CellCount != b.CellCount {
			return a.CellCount > b.CellCount
		}
		if a.Demand != b.Demand {
			return a.Demand > b.Demand
		}
		return a.Title < b.Title
	})
	for i := range r.FixList {
		r.FixList[i].Rank = i + 1
	}
	r.Summary.Fixes = len(r.FixList)

	for _, cr := range perCell {
		sort.SliceStable(cr.Findings, func(i, j int) bool {
			return sevRank[cr.Findings[i].Severity] > sevRank[cr.Findings[j].Severity]
		})
		r.Cells = append(r.Cells, *cr)
	}
	r.Summary.CellsWithIssue = len(r.Cells)
	sort.SliceStable(r.Cells, func(i, j int) bool {
		a, b := r.Cells[i], r.Cells[j]
		if sevRank[a.Worst] != sevRank[b.Worst] {
			return sevRank[a.Worst] > sevRank[b.Worst]
		}
		if a.Demand != b.Demand {
			return a.Demand > b.Demand
		}
		return a.Key < b.Key
	})
	return r
}

// NormTitle folds case, spacing and digits so counts don't split a group.
func NormTitle(t string) string {
	var b strings.Builder
	digit := false
	for _, r := range strings.ToLower(strings.Join(strings.Fields(t), " ")) {
		if unicode.IsDigit(r) {
			if !digit {
				b.WriteByte('#')
			}
			digit = true
			continue
		}
		digit = false
		b.WriteRune(r)
	}
	return b.String()
}

// groupTitle is the title when all occurrences agree, else the title with
// its numbers replaced by "N".
func groupTitle(titles map[string]int) string {
	if len(titles) == 1 {
		for t := range titles {
			return t
		}
	}
	var any string
	for t := range titles {
		if any == "" || t < any {
			any = t
		}
	}
	var b strings.Builder
	digit := false
	for _, r := range any {
		if unicode.IsDigit(r) {
			if !digit {
				b.WriteByte('N')
			}
			digit = true
			continue
		}
		digit = false
		b.WriteRune(r)
	}
	return b.String()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
