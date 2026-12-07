package aiskill

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hexilo/engine/broadcast"
	"hexilo/engine/llm"
	"hexilo/engine/skill"
)

type systemProvider struct {
	answer string
	system string
}

func (f *systemProvider) Model(llm.Role) string { return "fake" }
func (f *systemProvider) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	f.system = r.System
	return &llm.Response{Text: f.answer, Model: "fake"}, nil
}

func TestRoleCardRunner(t *testing.T) {
	s := &skill.Skill{Name: "text-clarity", Runner: skill.RunnerModel, RoleCard: &skill.RoleCard{
		Job: "Find unclear sentences", Report: []string{"sentences a reader must read twice"},
		Examples: []skill.Example{{Input: "Clear text.", Findings: nil}},
	}}
	p := &systemProvider{answer: `{"unsure":true,"unsure_reason":"it may be a quote","findings":[
		{"severity":"low","title":"Unclear sentence","evidence":["x"],"suggested_fix":"split it","confidence":1.4},
		{"severity":"low","title":"  ","evidence":[],"suggested_fix":"","confidence":0.5}]}`}
	b := &broadcast.Broadcast{Version: 3, Goal: "Plain language", Language: "bn"}
	budget := &fakeBudget{allow: true}
	ctx, col := WithCollector(WithBroadcast(WithBudget(context.Background(), budget), b))
	out, err := RoleCardRunner(p)(ctx, s, skill.Cell{Type: "text"}, []byte("Some text."))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Confidence != 1 || budget.calls != 1 {
		t.Fatalf("findings %+v, calls %d", out, budget.calls)
	}
	if u := col.Items(); len(u) != 1 || u[0].Skill != "text-clarity" || u[0].Reason != "it may be a quote" {
		t.Fatalf("unsure: %+v", u)
	}
	for _, want := range []string{"Find unclear sentences", "version 3", "Plain language", "Bangla", `Cell: "Clear text."`} {
		if !strings.Contains(p.system, want) {
			t.Fatalf("system prompt lacks %q:\n%s", want, p.system)
		}
	}
	if _, err := RoleCardRunner(p)(WithBudget(context.Background(), &fakeBudget{}), s, skill.Cell{}, nil); !errors.Is(err, ErrBudgetSpent) {
		t.Fatalf("spent budget: %v", err)
	}
	if _, err := RoleCardRunner(nil)(ctx, s, skill.Cell{}, nil); !errors.Is(err, ErrNoModel) {
		t.Fatalf("no model: %v", err)
	}
}

func TestJudge(t *testing.T) {
	p := &systemProvider{answer: `{"decision":"maybe","confidence":0.7,"reason":"odd"}`}
	ctx := WithBudget(context.Background(), &fakeBudget{allow: true})
	v, err := Judge(ctx, p, llm.RoleQueen, skill.Cell{Type: "page"}, []byte("<p>hi</p>"), skill.Finding{Title: "Thin content"}, "low confidence")
	if err != nil {
		t.Fatal(err)
	}
	if v.Decision != DecideUnsure || v.By != "queen:fake" {
		t.Fatalf("verdict %+v", v)
	}
}
