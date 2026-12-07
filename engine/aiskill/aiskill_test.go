package aiskill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hexilo/engine/llm"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
)

type fakeProvider struct {
	answer string
	prompt string
}

func (f *fakeProvider) Model(llm.Role) string { return "fake-bee" }
func (f *fakeProvider) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	f.prompt = r.Prompt
	return &llm.Response{Text: f.answer, Model: "fake-bee"}, nil
}

type fakeBudget struct {
	allow bool
	calls int
}

func (b *fakeBudget) Allow(context.Context) (bool, error)      { return b.allow, nil }
func (b *fakeBudget) Record(context.Context, queen.Call) error { b.calls++; return nil }

const handler = "app.get('/notes/:id', (req, res) => {\n  const note = db.get(req.params.id)\n  res.json(note)\n})\n"

func TestAccessControl(t *testing.T) {
	p := &fakeProvider{answer: `{"issues":[
		{"kind":"missing_ownership_check","where":"GET /notes/:id","line":2,"explanation":"Any user can read any note.","fix":"Check note.owner_id.","severity":"high","confidence":0.9},
		{"kind":"made_up","where":"x","line":1,"explanation":"","fix":"","severity":"low","confidence":1}]}`}
	r := skill.NewRegistry()
	Register(r, p)
	s, ok := r.Get("access-control")
	if !ok || !s.Supports("file") || s.MatchesPath(skill.Cell{Context: map[string]any{"path": "README.md"}}) {
		t.Fatal("registration")
	}
	ex := &skill.Executor{}
	cell := skill.Cell{CellID: "1", Type: "file", Context: map[string]any{"path": "src/app.js"}}

	if _, err := ex.Run(context.Background(), s, cell, []byte(handler)); !errors.Is(err, ErrNoBudget) {
		t.Fatalf("without budget: %v", err)
	}
	b := &fakeBudget{allow: true}
	out, err := ex.Run(WithBudget(context.Background(), b), s, cell, []byte(handler))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Title != "Missing ownership check: GET /notes/:id" || out[0].Severity != "high" ||
		out[0].Evidence[0] != "src/app.js:2: const note = db.get(req.params.id)" || b.calls != 1 {
		t.Fatalf("findings: %+v calls %d", out, b.calls)
	}
	if !strings.Contains(p.prompt, "   2| ") {
		t.Fatalf("prompt not line-numbered: %q", p.prompt)
	}

	// No handlers: skipped without a model call.
	if out, err := ex.Run(WithBudget(context.Background(), b), s, cell, []byte("module.exports = 1\n")); err != nil || len(out) != 0 || b.calls != 1 {
		t.Fatalf("plain module: %v %v calls %d", out, err, b.calls)
	}
	// Budget spent: an error (not checked), not a clean result.
	if _, err := ex.Run(WithBudget(context.Background(), &fakeBudget{}), s, cell, []byte(handler)); !errors.Is(err, ErrBudgetSpent) {
		t.Fatalf("spent budget: %v", err)
	}
}
