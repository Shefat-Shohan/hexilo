// Package heal prepares bandages and fixes for confirmed findings and decides,
// by policy, which may apply on their own.
//
// A fix is either applied by the engine ("auto": new cell content it can
// write back, e.g. a corrected text) or by a person ("manual": a change to
// make on their own system, e.g. a meta tag for a website). Either way it is
// healed only when a re-check no longer finds the problem.
//
// Autonomy is earned: an action is automatic only when the mission's policy
// lists it, the engine applies it itself, and it was prepared by rules. Text
// written by a model, and anything a person must apply, always waits for
// approval.
package heal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
)

// Kinds.
const (
	KindBandage = "bandage"
	KindFix     = "fix"
)

// How a fix is applied.
const (
	ApplyAuto   = "auto"   // the engine writes the new content back
	ApplyManual = "manual" // a person makes the change, then asks for a re-check
	ApplyBranch = "branch" // code: the engine commits the change to a new branch of the repo
)

// Policy decisions.
const (
	Automatic = "automatic"
	AskMe     = "ask_me"
)

// Actions: the names missions use in policy.automatic / policy.ask_me.
const (
	ActRemoveRepeatedWord = "remove repeated word"
	ActRewriteText        = "rewrite text"
	ActWriteText          = "write text"
	ActHideSection        = "hide section"
	ActMetaDescription    = "write meta description"
	ActEditPageHead       = "edit page head"
	ActManualFix          = "manual fix"

	// Repositories (Phase 6).
	ActFixCode           = "fix code"           // a code change plus a test that proves it
	ActUpgradeDependency = "upgrade dependency" // move a vulnerable package to its fixed version
	ActRotateSecret      = "rotate secret"      // bandage: a person replaces the leaked value where it is issued
)

// Known lists every action, for checking mission policies.
var Known = []string{ActRemoveRepeatedWord, ActRewriteText, ActWriteText, ActHideSection,
	ActMetaDescription, ActEditPageHead, ActManualFix, ActFixCode, ActUpgradeDependency, ActRotateSecret}

// InRepo reports whether an action changes a repository (prepared with a
// checkout and the test sandbox rather than by the Writer).
func InRepo(action string) bool { return action == ActFixCode || action == ActUpgradeDependency }

// Cell is what a fixer sees of a cell.
type Cell struct {
	Key     string
	Type    string
	Content []byte // text: the content; page: a digest of the page
	Context map[string]any
}

// Finding is the confirmed finding to heal.
type Finding struct {
	ID           int64
	Skill        string
	Title        string
	Evidence     []string
	SuggestedFix string
}

// Proposal is a prepared bandage or fix.
type Proposal struct {
	Kind    string
	Action  string
	Apply   string
	Summary string // what the change does, for the person approving it
	Before  string // the content (or snippet) it was prepared against
	After   string // new content (auto) or the change to make (manual)
	By      string // "rules" or "bee:<model>"
	// NeedsInput: a person must write After before approving (e.g. text for
	// an empty section). Never automatic.
	NeedsInput bool
}

// Decide applies the mission's policy to a proposal.
func Decide(p Policy, prop Proposal) string {
	if prop.Apply != ApplyAuto || prop.By != "rules" || prop.NeedsInput {
		return AskMe
	}
	for _, a := range p.Automatic {
		if strings.EqualFold(strings.TrimSpace(a), prop.Action) {
			return Automatic
		}
	}
	return AskMe
}

// Policy is the mission's healing policy.
type Policy = mission.Policy

// Plan lists the actions a finding would get, without preparing them: the
// heal stage applies automatic ones first, so the rest are prepared against
// the content those leave behind.
func Plan(c Cell, f Finding) []string {
	switch {
	case c.Type == "text" && f.Skill == "double-words":
		return []string{ActRemoveRepeatedWord}
	case c.Type == "text" && f.Skill == "todo-marker":
		return []string{ActRewriteText}
	case c.Type == "text" && f.Skill == "empty-text":
		return []string{ActHideSection, ActWriteText}
	case c.Type == "page" && f.Skill == "seo-tags" && strings.Contains(strings.ToLower(f.Title), "meta description"):
		return []string{ActMetaDescription}
	case c.Type == "page" && f.Skill == "seo-tags":
		return []string{ActEditPageHead}
	case c.Type == "file" && f.Skill == "gitleaks":
		return []string{ActRotateSecret, ActFixCode}
	case c.Type == "file" && f.Skill == "osv-scanner":
		return []string{ActUpgradeDependency}
	case c.Type == "file":
		return []string{ActFixCode}
	default:
		return []string{ActManualFix}
	}
}

// KindOf returns whether an action is a bandage or a fix.
func KindOf(action string) string {
	if action == ActHideSection || action == ActRotateSecret {
		return KindBandage
	}
	return KindFix
}

// Writer writes text with a model, within the run's budget. It may be nil.
type Writer struct {
	Provider llm.Provider
}

// Prepare builds the proposal for one action. A model is used only where
// rules cannot do the job; without one (or past the budget) the proposal
// falls back to rules or asks a person for input.
func (w *Writer) Prepare(ctx context.Context, action string, c Cell, f Finding, budget queen.Budget) (Proposal, error) {
	text := string(c.Content)
	p := Proposal{Kind: KindOf(action), Action: action, Apply: ApplyAuto, By: "rules", Before: text}
	switch action {
	case ActRemoveRepeatedWord:
		after, n := RemoveRepeatedWords(text)
		p.After = after
		p.Summary = fmt.Sprintf("Remove %d repeated word%s", n, plural(n))
	case ActRewriteText:
		p.Summary = "Rewrite the text without the leftover marker"
		after, by, err := w.write(ctx, budget, rewriteSystem, rewritePrompt(c, f))
		if err != nil {
			return p, err
		}
		if after == "" {
			after, by = RemoveMarkers(text), "rules"
		}
		p.After, p.By = after, by
	case ActHideSection:
		p.Summary = "Hide this section until it has content"
		p.After = text
	case ActWriteText:
		p.Summary = "Write the text for this section"
		p.NeedsInput = true
	case ActMetaDescription:
		p.Apply = ApplyManual
		p.Before = ""
		p.Summary = "Add this meta description to the page's <head> (replace the current one if there is one)"
		desc, by, err := w.write(ctx, budget, metaSystem, metaPrompt(c))
		if err != nil {
			return p, err
		}
		p.By = by
		if desc == "" {
			p.NeedsInput = true
		}
		p.After = `<meta name="description" content="` + attrEscape(desc) + `">`
	case ActRotateSecret:
		p.Apply, p.Before = ApplyManual, ""
		p.Summary = "Replace (rotate) this secret where it is issued, and revoke the old value: it is in the repository's history, " +
			"so anyone with access to the code has it. Removing it from the code does not undo that."
		p.After = strings.Join(f.Evidence, "\n")
	case ActEditPageHead:
		p.Apply, p.Before = ApplyManual, ""
		p.Summary = f.SuggestedFix
		if p.Summary == "" {
			p.Summary = "Fix: " + f.Title
		}
	default:
		p.Action, p.Apply, p.Before = ActManualFix, ApplyManual, ""
		p.Summary = f.SuggestedFix
		if p.Summary == "" {
			p.Summary = "Fix: " + f.Title
		}
	}
	return p, nil
}

// write asks the bee model for one piece of text. It returns "" (no error)
// when there is no model, the budget is spent or the call fails, so the
// caller falls back.
func (w *Writer) write(ctx context.Context, budget queen.Budget, system, prompt string) (string, string, error) {
	if w == nil || w.Provider == nil {
		return "", "rules", nil
	}
	ok, err := budget.Allow(ctx)
	if err != nil || !ok {
		return "", "rules", err
	}
	resp, callErr := w.Provider.Complete(ctx, llm.Request{
		Role: llm.RoleBee, System: system, Prompt: prompt, Schema: textSchema, MaxTokens: 4000,
	})
	call := queen.Call{Model: w.Provider.Model(llm.RoleBee), Err: callErr}
	if resp != nil {
		call.Model, call.Usage, call.Duration = resp.Model, resp.Usage, resp.Duration.Milliseconds()
	}
	if err := budget.Record(ctx, call); err != nil {
		return "", "rules", err
	}
	if callErr != nil {
		if ctx.Err() != nil {
			return "", "rules", ctx.Err()
		}
		return "", "rules", nil
	}
	var out struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(resp.Text), &out); err != nil {
		return "", "rules", nil
	}
	return strings.TrimSpace(out.Text), "bee:" + call.Model, nil
}

var textSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"text"},
	"properties":           map[string]any{"text": map[string]any{"type": "string"}},
}

const rewriteSystem = `You fix one problem in a short piece of website text.
Return the full corrected text in "text". Change only what the problem needs:
keep the wording, facts, line breaks and tone of everything else. Never invent
facts, prices, names or promises. If a marker such as TODO or FIXME asks for
information you do not have, remove the marker and its unfinished note rather
than guessing.`

func rewritePrompt(c Cell, f Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Problem: %s\n", f.Title)
	for _, e := range f.Evidence {
		fmt.Fprintf(&b, "Evidence: %s\n", e)
	}
	fmt.Fprintf(&b, "\nText (between the markers):\n<<<\n%s\n>>>\n", c.Content)
	return b.String()
}

const metaSystem = `You write the meta description for one web page: a plain,
accurate summary of what the page offers, 120 to 155 characters, in the page's
own language. Use only what the page says; do not invent claims, prices or
numbers. No quotes, no emoji, no keyword lists. Return it in "text".`

func metaPrompt(c Cell) string {
	return fmt.Sprintf("URL: %s\n\nPage (head tags, headings and visible text):\n%s\n", c.Key, c.Content)
}

// RemoveRepeatedWords drops the second of two identical words separated only
// by spaces or tabs ("the the" -> "the"). It returns the new text and how
// many it removed.
func RemoveRepeatedWords(s string) (string, int) {
	var b strings.Builder
	n := 0
	prevWord, prevEnd := "", -1
	i := 0
	for i < len(s) {
		loc := wordRe.FindStringIndex(s[i:])
		if loc == nil {
			b.WriteString(s[i:])
			break
		}
		start, end := i+loc[0], i+loc[1]
		word := s[start:end]
		gap := s[i:start]
		if prevEnd == i && prevWord != "" && strings.EqualFold(word, prevWord) && onlyBlanks(gap) && gap != "" && !isNumber(word) {
			n++ // skip the gap and the repeat
		} else {
			b.WriteString(gap)
			b.WriteString(word)
		}
		prevWord, prevEnd = word, end
		i = end
	}
	return b.String(), n
}

var wordRe = regexp.MustCompile(`[\p{L}\p{N}']+`)

func onlyBlanks(s string) bool {
	for _, r := range s {
		if r != ' ' && r != '\t' {
			return false
		}
	}
	return true
}

func isNumber(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

var (
	markerLine     = regexp.MustCompile(`^\s*(TODO|FIXME|XXX)\b`)
	markerSentence = regexp.MustCompile(`\s*\b(TODO|FIXME|XXX)\b[^.!?\n]*[.!?]?`)
)

// RemoveMarkers drops lines that start with a TODO/FIXME/XXX marker, and the
// marker's sentence elsewhere.
func RemoveMarkers(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, l := range lines {
		if markerLine.MatchString(l) {
			continue
		}
		out = append(out, strings.TrimRight(markerSentence.ReplaceAllString(l, ""), " \t"))
	}
	return strings.Join(out, "\n")
}

func attrEscape(s string) string {
	return strings.NewReplacer(`&`, "&amp;", `"`, "&quot;", `<`, "&lt;", `>`, "&gt;").Replace(s)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ErrNeedsInput is returned when a fix is approved without the text it needs.
var ErrNeedsInput = errors.New("heal: this fix needs text before it can be approved")

// WriteHead writes one head element for a page's fix pack: "title",
// "description" or "h1". It returns "" when there is no model or budget.
func (w *Writer) WriteHead(ctx context.Context, budget queen.Budget, field string, c Cell) (string, error) {
	system, ok := headSystems[field]
	if !ok {
		return "", fmt.Errorf("heal: no writer for %q", field)
	}
	text, _, err := w.write(ctx, budget, system, metaPrompt(c))
	return text, err
}

var headSystems = map[string]string{
	"description": metaSystem,
	"title": `You write the <title> for one web page: up to 60 characters, specific
to this page (not the same as the site's other pages), saying what it offers,
with the brand at the end after " | " if there is room. Use the page's own
language and only what the page says. Return the text only (no tags) in "text".`,
	"h1": `You write the main <h1> heading for one web page: a short heading that
names the page's main topic, in the page's own language, using only what the
page says. Return the text only (no tags) in "text".`,
}
