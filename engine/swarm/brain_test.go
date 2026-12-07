package swarm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"hexilo/engine/broadcast"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
	"hexilo/engine/store"
)

// brainProvider answers each kind of queen or bee call the brain makes.
type brainProvider struct {
	mu    sync.Mutex
	calls map[string]int
	chat  string // the chat answer JSON
}

func (p *brainProvider) Model(r llm.Role) string { return "fake-" + string(r) }
func (p *brainProvider) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	kind, text := "", ""
	switch {
	case r.System == firstSystem:
		kind, text = "first", `{"goal":"Find repeated words","rules":["Report each repeated word once"],"priorities":["clarity"],"escalate_below":0.3}`
	case r.System == steerSystem:
		kind, text = "steer", `{"change":false,"reason":"","add_rules":[],"remove_rules":[],"priorities":[],"escalate_below":-1,"add_ignore":[]}`
	case strings.HasPrefix(r.System, "A cheaper checker") && r.Role == llm.RoleBee:
		kind, text = "judge-bee", `{"decision":"unsure","confidence":0.5,"reason":"cannot tell from one cell"}`
	case strings.HasPrefix(r.System, "A cheaper checker"):
		kind, text = "judge-queen", `{"decision":"dismiss","confidence":0.9,"reason":"a harmless hunch, not a problem"}`
	case strings.Contains(r.System, "A person asks you"):
		kind, text = "chat", p.chat
	default:
		return nil, fmt.Errorf("unexpected call: %.80s", r.System)
	}
	p.mu.Lock()
	p.calls[kind]++
	p.mu.Unlock()
	return &llm.Response{Text: text, Model: p.Model(r.Role)}, nil
}

func (p *brainProvider) count(kind string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[kind]
}

// The mission's broadcast drops what it ignores (kept as rejected, with the
// filter as the reason) and hands low-confidence rule reports up the ladder:
// the bee model is unsure, so the queen decides.
func TestBroadcastFiltersAndEscalation(t *testing.T) {
	pool := testPool(t)
	m := testMission(t, 20, `verify: { mode: rules }
broadcast:
  goal: Check the texts
  escalate_below: 0.5
  ignore:
    - { skill: double-words, reason: not this time }
`)
	p := &brainProvider{calls: map[string]int{}}
	e := startEngine(t, pool, m, &queen.Queen{Provider: p})
	ctx := context.Background()
	runID, err := e.StartRun(ctx, RunRequest{Mission: m.Name, BudgetUSD: -1})
	if err != nil {
		t.Fatal(err)
	}
	if run := waitDone(t, e.Store, runID); run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, run.Error)
	}

	b, err := e.Store.GetBroadcast(ctx, runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The mission's goal and escalation stand; the queen adds her rules.
	if b.Version != 1 || b.Goal != "Check the texts" || b.EscalateBelow != 0.5 || len(b.Rules) != 1 || !strings.HasPrefix(b.Author, "queen:") {
		t.Fatalf("first broadcast: %+v", b)
	}
	rejected, _ := e.Store.ListFindings(ctx, runID, "rejected")
	dropped := 0
	for _, f := range rejected {
		if f.Skill == "double-words" && *f.VerifiedBy == "broadcast v1" && strings.Contains(*f.VerdictReason, "not this time") && f.BroadcastVersion == 1 {
			dropped++
		}
		if f.Skill == "flaky" {
			t.Fatalf("flaky report reached the board: %+v", f)
		}
	}
	if dropped != 5 {
		t.Fatalf("dropped by the broadcast: %d, want 5", dropped)
	}
	// Every flaky report (confidence 0.1) went bee -> queen and was dismissed.
	esc, err := e.Store.ListEscalations(ctx, runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(esc) != 20 || p.count("judge-bee") != 20 || p.count("judge-queen") != 20 {
		t.Fatalf("escalations %d, bee judged %d, queen judged %d; want 20 each", len(esc), p.count("judge-bee"), p.count("judge-queen"))
	}
	for _, x := range esc {
		if x.State != store.EscDismissed || x.DecidedBy != "queen:fake-queen" || x.FromBrain != "rule" || x.Finding == nil || x.FindingID != nil {
			t.Fatalf("escalation: %+v", x)
		}
	}
	sum, _ := e.Store.RunSummary(ctx, runID)
	if sum.Escalations[store.EscDismissed] != 20 || sum.BroadcastVersion != 1 {
		t.Fatalf("summary: %+v", sum)
	}
}

// A chat proposal sent to the swarm mid-run changes what bees report from
// the next cell they claim.
func TestRebroadcastMidRun(t *testing.T) {
	pool := testPool(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	reg := testRegistry()
	reg.RegisterBuiltin("gate", []string{"text"}, func(ctx context.Context, _ skill.Cell, _ []byte) ([]skill.Finding, error) {
		first := false
		once.Do(func() { first = true })
		if first {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil, nil
	})
	var y strings.Builder
	y.WriteString("mission: gated\nsource:\n  type: list\n  cells:\n")
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&y, "    - key: c%d\n      content: \"the the problem\"\n", i)
	}
	y.WriteString("cell: text\nskills: [gate, double-words]\nbees: 1\nverify: { mode: rules }\n")
	m, err := mission.Parse([]byte(y.String()), reg)
	if err != nil {
		t.Fatal(err)
	}
	p := &brainProvider{calls: map[string]int{}, chat: `{"answer":"Repeated words are noise here; I can tell the bees to ignore them.",
		"proposal":{"propose":true,"reason":"repeated words are noise","goal":"","add_rules":[],"remove_rules":[],"priorities":[],
		"language":"","escalate_below":-1,"add_ignore":[{"skill":"","title_contains":"repeated","below_severity":"","reason":"noise"}],"remove_ignore":[]}}`}
	e := startEngine(t, pool, m, &queen.Queen{Provider: p}, func(e *Engine) { e.Skills = reg })
	ctx := context.Background()
	runID, err := e.StartRun(ctx, RunRequest{Mission: m.Name, BudgetUSD: -1})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the bee never reached the first cell")
	}
	_, answer, err := e.Chat(ctx, runID, "Too many repeated-word reports, can we skip them?", 0)
	if err != nil {
		t.Fatal(err)
	}
	if answer.Proposal == nil || len(answer.Proposal.AddIgnore) != 1 {
		t.Fatalf("answer: %+v", answer)
	}
	v, err := e.SendProposal(ctx, runID, answer.ID)
	if err != nil || v != 2 {
		t.Fatalf("send proposal: v%d, %v", v, err)
	}
	if _, err := e.SendProposal(ctx, runID, answer.ID); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second send: %v, want a conflict", err)
	}
	close(release)
	if run := waitDone(t, e.Store, runID); run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, run.Error)
	}

	all, _ := e.Store.ListFindings(ctx, runID, "")
	byVersion := map[int]map[string]int{1: {}, 2: {}}
	for _, f := range all {
		byVersion[f.BroadcastVersion][f.State]++
	}
	// The gated cell was claimed under v1 and reports; the other 11 run under v2.
	if byVersion[1]["confirmed"] != 1 || byVersion[2]["rejected"] != 11 || len(all) != 12 {
		t.Fatalf("findings by broadcast version: %v", byVersion)
	}
	if _, err := e.Rebroadcast(ctx, runID, broadcastChangeForTest()); !errors.Is(err, ErrRunOver) {
		t.Fatalf("re-broadcast after the run: %v, want ErrRunOver", err)
	}
	chat, _ := e.Store.ListChat(ctx, runID, 10)
	if len(chat) != 2 || chat[1].AppliedVersion == nil || *chat[1].AppliedVersion != 2 {
		t.Fatalf("chat: %+v", chat)
	}
}

func TestBanglaDetection(t *testing.T) {
	if !bangla("এই রানে কী পাওয়া গেছে?") || bangla("What did the run find?") || !bangla("SEO নিয়ে কী সমস্যা?") {
		t.Fatal("bangla detection")
	}
}

func broadcastChangeForTest() broadcast.Change {
	return broadcast.Change{AddRules: []string{"Too late"}}
}
