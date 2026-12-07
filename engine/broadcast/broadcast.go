// Package broadcast is the queen's current instructions to every bee of a
// run: the goal, rules in plain language, priorities, the report language,
// when to escalate, and which reports to ignore.
//
// Model bees and the queen read the rules as text. Rule bees (tools) cannot,
// so the structured parts act on their reports: Ignore drops matching ones,
// and EscalateBelow hands low-confidence ones to a stronger brain. A new
// version takes effect on the next cell a bee claims.
package broadcast

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Broadcast is one version of the instructions.
type Broadcast struct {
	Version    int      `json:"version"`
	Goal       string   `json:"goal"`
	Rules      []string `json:"rules"`
	Priorities []string `json:"priorities"`
	Language   string   `json:"language"` // en | bn: the language reports and chat answers use
	// EscalateBelow: reports with a lower confidence go to a stronger brain
	// instead of being reported as they are (0 = never).
	EscalateBelow float64  `json:"escalate_below"`
	Ignore        []Filter `json:"ignore"`
}

// Filter drops reports. Empty fields match anything; at least one is set.
type Filter struct {
	Skill         string `json:"skill,omitempty"`
	TitleContains string `json:"title_contains,omitempty"` // case-insensitive
	BelowSeverity string `json:"below_severity,omitempty"` // drops reports less severe than this
	Reason        string `json:"reason,omitempty"`
}

// Report is what a filter looks at.
type Report struct {
	Skill    string
	Title    string
	Severity string
}

var severities = []string{"info", "low", "medium", "high", "critical"}

// Limits keep a broadcast small enough to send with every bee call.
const (
	maxRules     = 20
	maxRuleLen   = 300
	maxFilters   = 20
	maxGoalLen   = 600
	maxPriorites = 10
)

// Normalize trims the broadcast and checks it.
func (b *Broadcast) Normalize() error {
	b.Goal = strings.TrimSpace(b.Goal)
	b.Rules = cleanList(b.Rules)
	b.Priorities = cleanList(b.Priorities)
	b.Language = strings.ToLower(strings.TrimSpace(b.Language))
	if b.Language == "" {
		b.Language = "en"
	}
	var errs []error
	if utf8.RuneCountInString(b.Goal) > maxGoalLen {
		errs = append(errs, fmt.Errorf("goal is longer than %d characters", maxGoalLen))
	}
	if len(b.Rules) > maxRules {
		errs = append(errs, fmt.Errorf("at most %d rules", maxRules))
	}
	for _, r := range b.Rules {
		if utf8.RuneCountInString(r) > maxRuleLen {
			errs = append(errs, fmt.Errorf("rule %q is longer than %d characters", string([]rune(r)[:40])+"…", maxRuleLen))
		}
	}
	if len(b.Priorities) > maxPriorites {
		errs = append(errs, fmt.Errorf("at most %d priorities", maxPriorites))
	}
	if b.Language != "en" && b.Language != "bn" {
		errs = append(errs, fmt.Errorf("language must be en or bn, not %q", b.Language))
	}
	if b.EscalateBelow < 0 || b.EscalateBelow > 1 {
		errs = append(errs, errors.New("escalate_below must be between 0 and 1"))
	}
	if len(b.Ignore) > maxFilters {
		errs = append(errs, fmt.Errorf("at most %d ignore filters", maxFilters))
	}
	out := b.Ignore[:0]
	for _, f := range b.Ignore {
		f.Skill = strings.TrimSpace(f.Skill)
		f.TitleContains = strings.TrimSpace(f.TitleContains)
		f.BelowSeverity = strings.ToLower(strings.TrimSpace(f.BelowSeverity))
		f.Reason = strings.TrimSpace(f.Reason)
		if f.Skill == "" && f.TitleContains == "" && f.BelowSeverity == "" {
			errs = append(errs, errors.New("an ignore filter needs a skill, a title or a severity"))
			continue
		}
		if f.BelowSeverity != "" && !slices.Contains(severities, f.BelowSeverity) {
			errs = append(errs, fmt.Errorf("below_severity %q is not a severity", f.BelowSeverity))
			continue
		}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	b.Ignore = out
	if b.Rules == nil {
		b.Rules = []string{}
	}
	if b.Priorities == nil {
		b.Priorities = []string{}
	}
	if b.Ignore == nil {
		b.Ignore = []Filter{}
	}
	return errors.Join(errs...)
}

func cleanList(in []string) []string {
	out := []string{}
	for _, s := range in {
		s = strings.Join(strings.Fields(s), " ")
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Clip shortens what a model wrote to fit the limits, so one long rule does
// not make a whole broadcast invalid: rules and the goal are cut, extra rules
// and priorities dropped.
func Clip(goal string, rules, priorities []string) (string, []string, []string) {
	cut := func(s string, n int) string {
		if r := []rune(strings.TrimSpace(s)); len(r) > n {
			return string(r[:n-1]) + "…"
		}
		return strings.TrimSpace(s)
	}
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		if len(out) == maxRules {
			break
		}
		out = append(out, cut(r, maxRuleLen))
	}
	if len(priorities) > maxPriorites {
		priorities = priorities[:maxPriorites]
	}
	return cut(goal, maxGoalLen), out, priorities
}

// Drops returns the filter that drops a report, or nil.
func (b *Broadcast) Drops(r Report) *Filter {
	if b == nil {
		return nil
	}
	for i, f := range b.Ignore {
		if f.Skill != "" && f.Skill != r.Skill {
			continue
		}
		if f.TitleContains != "" && !strings.Contains(strings.ToLower(r.Title), strings.ToLower(f.TitleContains)) {
			continue
		}
		if f.BelowSeverity != "" && rank(r.Severity) >= rank(f.BelowSeverity) {
			continue
		}
		return &b.Ignore[i]
	}
	return nil
}

func rank(sev string) int { return slices.Index(severities, sev) }

// Escalates reports whether a report's confidence is low enough to hand up.
func (b *Broadcast) Escalates(confidence float64) bool {
	return b != nil && b.EscalateBelow > 0 && confidence < b.EscalateBelow
}

// Describe is a filter in words, for logs and the UI.
func (f Filter) Describe() string {
	var parts []string
	if f.Skill != "" {
		parts = append(parts, f.Skill+" reports")
	} else {
		parts = append(parts, "reports")
	}
	if f.TitleContains != "" {
		parts = append(parts, fmt.Sprintf("about %q", f.TitleContains))
	}
	if f.BelowSeverity != "" {
		parts = append(parts, "less severe than "+f.BelowSeverity)
	}
	s := "ignore " + strings.Join(parts, " ")
	if f.Reason != "" {
		s += " (" + f.Reason + ")"
	}
	return s
}

// Change is an edit to a broadcast: what a person, the chat or the queen's
// steering proposes.
type Change struct {
	Goal          string   `json:"goal,omitempty"`
	AddRules      []string `json:"add_rules,omitempty"`
	RemoveRules   []string `json:"remove_rules,omitempty"`
	Priorities    []string `json:"priorities,omitempty"`
	Language      string   `json:"language,omitempty"`
	EscalateBelow *float64 `json:"escalate_below,omitempty"`
	AddIgnore     []Filter `json:"add_ignore,omitempty"`
	RemoveIgnore  []Filter `json:"remove_ignore,omitempty"`
	Reason        string   `json:"reason"`
}

// Empty reports whether the change changes nothing.
func (c Change) Empty() bool {
	return c.Goal == "" && len(c.AddRules) == 0 && len(c.RemoveRules) == 0 && len(c.Priorities) == 0 &&
		c.Language == "" && c.EscalateBelow == nil && len(c.AddIgnore) == 0 && len(c.RemoveIgnore) == 0
}

// Apply returns the next version: b with the change made.
func (b Broadcast) Apply(c Change) (Broadcast, error) {
	n := b
	n.Version = b.Version + 1
	n.Rules = slices.Clone(b.Rules)
	n.Priorities = slices.Clone(b.Priorities)
	n.Ignore = slices.Clone(b.Ignore)
	if c.Goal != "" {
		n.Goal = c.Goal
	}
	for _, r := range c.RemoveRules {
		r = strings.Join(strings.Fields(r), " ")
		n.Rules = slices.DeleteFunc(n.Rules, func(x string) bool { return strings.EqualFold(x, r) })
	}
	n.Rules = append(n.Rules, c.AddRules...)
	if len(c.Priorities) > 0 {
		n.Priorities = c.Priorities
	}
	if c.Language != "" {
		n.Language = c.Language
	}
	if c.EscalateBelow != nil {
		n.EscalateBelow = *c.EscalateBelow
	}
	for _, f := range c.RemoveIgnore {
		n.Ignore = slices.DeleteFunc(n.Ignore, func(x Filter) bool {
			return x.Skill == f.Skill && strings.EqualFold(x.TitleContains, f.TitleContains) && x.BelowSeverity == f.BelowSeverity
		})
	}
	n.Ignore = append(n.Ignore, c.AddIgnore...)
	if err := n.Normalize(); err != nil {
		return b, err
	}
	return n, nil
}

// Text is the broadcast as bees and the queen read it in a prompt.
func (b *Broadcast) Text() string {
	if b == nil {
		return ""
	}
	var s strings.Builder
	fmt.Fprintf(&s, "Queen's broadcast, version %d.\n", b.Version)
	if b.Goal != "" {
		fmt.Fprintf(&s, "Goal: %s\n", b.Goal)
	}
	if len(b.Priorities) > 0 {
		fmt.Fprintf(&s, "Priorities, most important first: %s\n", strings.Join(b.Priorities, "; "))
	}
	if len(b.Rules) > 0 {
		s.WriteString("Rules:\n")
		for _, r := range b.Rules {
			fmt.Fprintf(&s, "- %s\n", r)
		}
	}
	for _, f := range b.Ignore {
		fmt.Fprintf(&s, "- %s\n", strings.ToUpper(f.Describe()[:1])+f.Describe()[1:])
	}
	if b.Language == "bn" {
		s.WriteString("Write titles, evidence notes and fixes in Bangla (বাংলা); keep code, URLs and quotes as they are.\n")
	}
	return s.String()
}
