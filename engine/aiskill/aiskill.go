// Package aiskill holds bee skills that ask a model, for checks rules cannot
// express. They run in-process like builtin skills and spend the run's LLM
// budget, which the scan stage passes in through the context.
//
// access-control: reads one source file and reports request handlers that
// act on a record named by the request (an id in the URL or body) without
// checking that the caller may do so, or sensitive routes with no login check.
package aiskill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"hexilo/engine/llm"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
)

type budgetKey struct{}

// WithBudget returns a context carrying the run's LLM budget for AI skills.
func WithBudget(ctx context.Context, b queen.Budget) context.Context {
	return context.WithValue(ctx, budgetKey{}, b)
}

// ErrNoBudget means an AI skill ran outside a scan (no budget in ctx).
var ErrNoBudget = errors.New("aiskill: no run budget in context")

// ErrBudgetSpent is returned when the run's LLM budget is used up, so the
// cell is reported as not checked rather than clean.
var ErrBudgetSpent = errors.New("run LLM budget reached; not checked")

// ErrNoModel is returned when the engine has no LLM provider.
var ErrNoModel = errors.New("no LLM provider configured (SWARM_LLM_PROVIDER); not checked")

// Register adds the AI skills. With a nil provider they still exist (so
// missions load) but report every cell as not checked.
func Register(r *skill.Registry, p llm.Provider) {
	RegisterWebsite(r, p)
	r.RegisterBuiltinSkill(&skill.Skill{
		Name:        "access-control",
		Description: "AI bee: request handlers that read or change another user's records, or sensitive routes without a login check",
		CellTypes:   []string{"file"},
		Paths:       []string{"*.js", "*.mjs", "*.cjs", "*.ts", "*.jsx", "*.tsx", "*.py", "*.go", "*.rb", "*.php", "*.java"},
		UsesModel:   true,
	}, func(ctx context.Context, c skill.Cell, content []byte) ([]skill.Finding, error) {
		return accessControl(ctx, p, c, content)
	})
}

// handlerRe spots files that handle requests; others are skipped for free.
var handlerRe = regexp.MustCompile(`(?i)\b(app|router|server|api)\.(get|post|put|patch|delete|use|all|route)\s*\(|createServer|HandleFunc|@(app|router|bp)\.(route|get|post|put|delete)|req\.(params|query|body|url|method)|request\.(args|form|json|path)|url\.pathname`)

// maxSource caps the file sent to the model.
const maxSource = 60 << 10

// Kinds of access problem; the title is built from these so a re-check of
// the same problem gets the same title.
var kinds = map[string]string{
	"missing_ownership_check": "Missing ownership check",
	"missing_authentication":  "Missing login check",
	"missing_role_check":      "Missing permission check",
}

func accessControl(ctx context.Context, p llm.Provider, c skill.Cell, content []byte) ([]skill.Finding, error) {
	path, _ := c.Context["path"].(string)
	lp := strings.ToLower(path)
	if strings.Contains(lp, "test") || strings.Contains(lp, "spec") || !handlerRe.Match(content) {
		return nil, nil // no request handlers: nothing to judge
	}
	if p == nil {
		return nil, ErrNoModel
	}
	budget, _ := ctx.Value(budgetKey{}).(queen.Budget)
	if budget == nil {
		return nil, ErrNoBudget
	}
	ok, err := budget.Allow(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrBudgetSpent
	}
	src, cut := numbered(content, maxSource)
	prompt := fmt.Sprintf("File: %s\n", path)
	if cut {
		prompt += "Only the start of the file is shown (it is long); judge only what is shown.\n"
	}
	prompt += "\n" + src
	sys := system
	if b := BroadcastFrom(ctx); b != nil {
		sys += "\n\nThe queen's current instructions to every bee. They override your defaults:\n" + b.Text()
	}
	resp, callErr := p.Complete(ctx, llm.Request{Role: llm.RoleBee, System: sys, Prompt: prompt, Schema: schema, MaxTokens: 6000})
	call := queen.Call{Model: p.Model(llm.RoleBee), Err: callErr}
	if resp != nil {
		call.Model, call.Usage, call.Duration = resp.Model, resp.Usage, resp.Duration.Milliseconds()
	}
	if err := budget.Record(ctx, call); err != nil {
		return nil, err
	}
	if callErr != nil {
		return nil, fmt.Errorf("model call failed: %w", callErr)
	}
	var out struct {
		Issues []struct {
			Kind        string  `json:"kind"`
			Where       string  `json:"where"`
			Line        int     `json:"line"`
			Explanation string  `json:"explanation"`
			Fix         string  `json:"fix"`
			Severity    string  `json:"severity"`
			Confidence  float64 `json:"confidence"`
		} `json:"issues"`
	}
	if err := json.Unmarshal([]byte(resp.Text), &out); err != nil {
		return nil, fmt.Errorf("model answer is not the expected JSON: %w", err)
	}
	lines := strings.Split(string(content), "\n")
	var findings []skill.Finding
	for _, is := range out.Issues {
		label, ok := kinds[is.Kind]
		if !ok || strings.TrimSpace(is.Where) == "" {
			continue
		}
		ev := []string{}
		if is.Line >= 1 && is.Line <= len(lines) {
			ev = append(ev, fmt.Sprintf("%s:%d: %s", path, is.Line, clip(strings.TrimSpace(lines[is.Line-1]), 300)))
		}
		ev = append(ev, clip(is.Explanation, 900))
		sev := is.Severity
		if sev != "medium" && sev != "high" && sev != "critical" {
			sev = "medium"
		}
		findings = append(findings, skill.Finding{
			Severity:     sev,
			Title:        label + ": " + clip(strings.TrimSpace(is.Where), 120),
			Evidence:     ev,
			SuggestedFix: is.Fix,
			Confidence:   min(max(is.Confidence, 0), 1),
		})
	}
	return findings, nil
}

// numbered prefixes each line with its number, up to limit bytes.
func numbered(content []byte, limit int) (string, bool) {
	var b strings.Builder
	cut := false
	for i, l := range strings.Split(string(content), "\n") {
		line := fmt.Sprintf("%4d| %s\n", i+1, l)
		if b.Len()+len(line) > limit {
			cut = true
			break
		}
		b.WriteString(line)
	}
	return b.String(), cut
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

const system = `You are a security reviewer checking one source file of a web application for broken access control.

Report only these problems, each tied to a specific request handler in this file:
- missing_ownership_check: the handler reads, changes or deletes a record chosen by the request (an id in the path, query or body) and never checks that the record belongs to the caller (or that the caller may see it). Classic IDOR.
- missing_authentication: a handler that reads or changes private data, or does something privileged, runs without any check that the caller is logged in.
- missing_role_check: an admin-only or otherwise privileged action that any logged-in user can trigger.

Rules:
- Judge only code you can see. A check counts if it is anywhere on the handler's path in this file (middleware, an early return, a WHERE clause that filters by the caller's id).
- Do not report injection, secrets, validation, rate limits or style; other checks cover them.
- Do not report public data meant for everyone (health checks, public listings).
- "where" names the handler the way the code does, e.g. "GET /notes/:id" or "deleteUser()". Keep it short and stable.
- "line" is the line number (from the left margin) where the record is fetched or the action happens.
- "explanation" says in one or two plain sentences what an attacker can do.
- "fix" says what check to add, concretely for this code.
- "confidence" is how sure you are this is a real, exploitable gap (0 to 1).
- If there is no such problem, return an empty list.`

var schema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"issues"},
	"properties": map[string]any{
		"issues": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"kind", "where", "line", "explanation", "fix", "severity", "confidence"},
				"properties": map[string]any{
					"kind":        map[string]any{"type": "string", "enum": []string{"missing_ownership_check", "missing_authentication", "missing_role_check"}},
					"where":       map[string]any{"type": "string"},
					"line":        map[string]any{"type": "integer"},
					"explanation": map[string]any{"type": "string"},
					"fix":         map[string]any{"type": "string"},
					"severity":    map[string]any{"type": "string", "enum": []string{"medium", "high", "critical"}},
					"confidence":  map[string]any{"type": "number"},
				},
			},
		},
	},
}
