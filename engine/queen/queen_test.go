package queen

import (
	"context"
	"errors"
	"strings"
	"testing"

	"hexilo/engine/llm"
)

type fakeProvider struct {
	text string
	err  error
	reqs []llm.Request
}

func (f *fakeProvider) Model(llm.Role) string { return "fake-queen" }
func (f *fakeProvider) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	f.reqs = append(f.reqs, r)
	return &llm.Response{Text: f.text, Model: "fake-queen", Usage: llm.Usage{InputTokens: 100, OutputTokens: 20}}, f.err
}

type fakeBudget struct {
	allow bool
	calls []Call
}

func (b *fakeBudget) Allow(context.Context) (bool, error) { return b.allow, nil }
func (b *fakeBudget) Record(_ context.Context, c Call) error {
	b.calls = append(b.calls, c)
	return nil
}

var cell = Cell{Key: "pricing", Type: "text", Content: []byte("TODO price"), Context: map[string]any{}}

func findings() []Finding {
	return []Finding{
		{ID: 1, Skill: "todo-marker", Severity: "medium", Title: "Unfinished marker", Confidence: 0.9},
		{ID: 2, Skill: "todo-marker", Severity: "low", Title: "Maybe a todo", Confidence: 0.3},
		{ID: 3, Skill: "other", Severity: "medium", Title: "unfinished  MARKER", Confidence: 0.8},
		{ID: 4, Skill: "double-words", Severity: "low", Title: "Repeated word", Confidence: 0.95},
	}
}

func byID(vs []Verdict) map[int64]Verdict {
	m := map[int64]Verdict{}
	for _, v := range vs {
		m[v.FindingID] = v
	}
	return m
}

func TestRulesOnly(t *testing.T) {
	q := &Queen{}
	vs, err := q.Verify(context.Background(), ModeQueen, 0.5, cell, findings(), &fakeBudget{allow: true})
	if err != nil {
		t.Fatal(err)
	}
	m := byID(vs)
	if len(vs) != 4 {
		t.Fatalf("want 4 verdicts, got %d", len(vs))
	}
	if m[1].Decision != Confirm || m[4].Decision != Confirm {
		t.Fatalf("confirms wrong: %+v", m)
	}
	if m[2].Decision != Reject || !strings.Contains(m[2].Reason, "below threshold") {
		t.Fatalf("low confidence not rejected: %+v", m[2])
	}
	if m[3].Decision != Merge || m[3].MergeInto != 1 {
		t.Fatalf("duplicate not merged into highest confidence: %+v", m[3])
	}
}

func TestQueenDecides(t *testing.T) {
	p := &fakeProvider{text: `{"verdicts":[
		{"finding_id":1,"decision":"confirm","merge_into":0,"reason":"Marker visible in text"},
		{"finding_id":4,"decision":"reject","merge_into":0,"reason":"Intentional repetition"},
		{"finding_id":99,"decision":"confirm","merge_into":0,"reason":"not ours"}]}`}
	b := &fakeBudget{allow: true}
	q := &Queen{Provider: p}
	vs, err := q.Verify(context.Background(), ModeQueen, 0.5, cell, findings(), b)
	if err != nil {
		t.Fatal(err)
	}
	m := byID(vs)
	if len(vs) != 4 || m[1].By != "queen:fake-queen" || m[4].Decision != Reject {
		t.Fatalf("queen verdicts not applied: %+v", m)
	}
	if len(b.calls) != 1 || b.calls[0].Usage.InputTokens != 100 {
		t.Fatalf("call not recorded: %+v", b.calls)
	}
	// Only rule survivors go to the model, and customer content is fenced.
	if strings.Contains(p.reqs[0].Prompt, `"id": 2`) || !strings.Contains(p.reqs[0].Prompt, "<cell_content>") {
		t.Fatalf("prompt wrong:\n%s", p.reqs[0].Prompt)
	}
}

func TestQueenFallbacks(t *testing.T) {
	cases := map[string]struct {
		p      *fakeProvider
		allow  bool
		reason string
		calls  int
	}{
		"budget":    {&fakeProvider{}, false, "budget reached", 0},
		"refusal":   {&fakeProvider{err: llm.ErrRefused}, true, "refused", 1},
		"bad json":  {&fakeProvider{text: "not json"}, true, "invalid JSON", 1},
		"api error": {&fakeProvider{err: errors.New("503")}, true, "503", 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			b := &fakeBudget{allow: tc.allow}
			vs, err := (&Queen{Provider: tc.p}).Verify(context.Background(), ModeQueen, 0.5, cell, findings(), b)
			if err != nil {
				t.Fatal(err)
			}
			m := byID(vs)
			if m[1].Decision != Confirm || !strings.Contains(m[1].Reason, tc.reason) {
				t.Fatalf("want rules confirm mentioning %q, got %+v", tc.reason, m[1])
			}
			if len(b.calls) != tc.calls {
				t.Fatalf("recorded %d calls, want %d", len(b.calls), tc.calls)
			}
		})
	}
}

func TestReconcileInvalidMerge(t *testing.T) {
	fs := []Finding{{ID: 1}, {ID: 2}, {ID: 3}}
	var mv modelVerdicts
	mv.Verdicts = append(mv.Verdicts,
		struct {
			FindingID int64  `json:"finding_id"`
			Decision  string `json:"decision"`
			MergeInto int64  `json:"merge_into"`
			Reason    string `json:"reason"`
		}{1, Merge, 1, "self"},
		struct {
			FindingID int64  `json:"finding_id"`
			Decision  string `json:"decision"`
			MergeInto int64  `json:"merge_into"`
			Reason    string `json:"reason"`
		}{2, Reject, 0, "nope"},
		struct {
			FindingID int64  `json:"finding_id"`
			Decision  string `json:"decision"`
			MergeInto int64  `json:"merge_into"`
			Reason    string `json:"reason"`
		}{3, Merge, 2, "into rejected"},
	)
	m := byID(reconcile(fs, mv, "queen:x"))
	if m[1].Decision != Confirm || m[3].Decision != Confirm || m[2].Decision != Reject {
		t.Fatalf("invalid merges not repaired: %+v", m)
	}
}

func TestModeNone(t *testing.T) {
	vs, _ := (&Queen{}).Verify(context.Background(), ModeNone, 0.5, cell, findings(), &fakeBudget{})
	for _, v := range vs {
		if v.Decision != Confirm {
			t.Fatalf("mode none must confirm all: %+v", v)
		}
	}
}

func TestContentTruncationIsAnnounced(t *testing.T) {
	big := Cell{Key: "k", Type: "text", Content: []byte(strings.Repeat("a", 100))}
	p, _ := buildPrompt(big, nil, 10)
	if !strings.Contains(p, "first 10 of 100 bytes") {
		t.Fatalf("truncation not announced:\n%s", p)
	}
}
