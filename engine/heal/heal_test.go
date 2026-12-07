package heal

import (
	"context"
	"testing"
)

func TestRemoveRepeatedWords(t *testing.T) {
	cases := []struct {
		in, want string
		n        int
	}{
		{"Welcome to the the hive.", "Welcome to the hive.", 1},
		{"Our launch post. We we are excited.", "Our launch post. We are excited.", 1},
		{"no repeats here", "no repeats here", 0},
		{"pay 10 10 times", "pay 10 10 times", 0},       // numbers are left alone
		{"the, the end", "the, the end", 0},             // punctuation between: not a plain repeat
		{"end the\nthe start", "end the\nthe start", 0}, // across lines: not flagged by the skill either
		{"a a a", "a", 2},
	}
	for _, c := range cases {
		got, n := RemoveRepeatedWords(c.in)
		if got != c.want || n != c.n {
			t.Errorf("%q: got %q (%d), want %q (%d)", c.in, got, n, c.want, c.n)
		}
	}
}

func TestRemoveMarkers(t *testing.T) {
	cases := map[string]string{
		"Plans start at $9 per month.\nTODO: confirm the enterprise price with sales.": "Plans start at $9 per month.",
		"Our launch post. FIXME add screenshots. We are excited.":                      "Our launch post. We are excited.",
		"Add it to your todo list.":                                                    "Add it to your todo list.", // lowercase todo is ordinary text
	}
	for in, want := range cases {
		if got := RemoveMarkers(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestDecide(t *testing.T) {
	pol := Policy{Automatic: []string{"Remove repeated word", "rewrite text", "edit page head"}}
	cases := []struct {
		p    Proposal
		want string
	}{
		{Proposal{Action: ActRemoveRepeatedWord, Apply: ApplyAuto, By: "rules"}, Automatic},
		{Proposal{Action: ActRewriteText, Apply: ApplyAuto, By: "bee:gpt-5-mini"}, AskMe}, // model-written
		{Proposal{Action: ActRewriteText, Apply: ApplyAuto, By: "rules"}, Automatic},
		{Proposal{Action: ActEditPageHead, Apply: ApplyManual, By: "rules"}, AskMe}, // a person applies it
		{Proposal{Action: ActWriteText, Apply: ApplyAuto, By: "rules", NeedsInput: true}, AskMe},
		{Proposal{Action: ActHideSection, Apply: ApplyAuto, By: "rules"}, AskMe}, // not listed
	}
	for _, c := range cases {
		if got := Decide(pol, c.p); got != c.want {
			t.Errorf("%+v: got %s, want %s", c.p, got, c.want)
		}
	}
}

func TestPrepareWithoutModel(t *testing.T) {
	var w *Writer // no model: rules only
	ctx := context.Background()
	text := Cell{Type: "text", Content: []byte("Hi.\nTODO: add prices.")}
	p, err := w.Prepare(ctx, ActRewriteText, text, Finding{Skill: "todo-marker"}, nil)
	if err != nil || p.After != "Hi." || p.By != "rules" || p.Apply != ApplyAuto || p.Kind != KindFix {
		t.Fatalf("rewrite: %+v %v", p, err)
	}
	p, _ = w.Prepare(ctx, ActWriteText, Cell{Type: "text"}, Finding{Skill: "empty-text"}, nil)
	if !p.NeedsInput || p.After != "" {
		t.Fatalf("write text: %+v", p)
	}
	page := Cell{Type: "page", Key: "https://s/", Content: []byte("<title>S</title>")}
	p, _ = w.Prepare(ctx, ActMetaDescription, page, Finding{Skill: "seo-tags", Title: "Page has no meta description"}, nil)
	if p.Apply != ApplyManual || !p.NeedsInput || p.After != `<meta name="description" content="">` {
		t.Fatalf("meta: %+v", p)
	}
	if got := Plan(Cell{Type: "text"}, Finding{Skill: "empty-text"}); len(got) != 2 || KindOf(got[0]) != KindBandage {
		t.Fatalf("plan: %v", got)
	}
	if got := Plan(Cell{Type: "page"}, Finding{Skill: "axe"}); got[0] != ActManualFix {
		t.Fatalf("plan: %v", got)
	}
}
