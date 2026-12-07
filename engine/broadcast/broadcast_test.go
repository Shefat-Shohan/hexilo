package broadcast

import (
	"strings"
	"testing"
)

func TestNormalizeDropsApply(t *testing.T) {
	b := Broadcast{Version: 1, Goal: " Find problems ", Rules: []string{"a  rule", "a rule", ""}, Ignore: []Filter{{Skill: "seo-tags", BelowSeverity: "medium"}}}
	if err := b.Normalize(); err != nil {
		t.Fatal(err)
	}
	if b.Goal != "Find problems" || len(b.Rules) != 1 || b.Language != "en" {
		t.Fatalf("normalize: %+v", b)
	}
	if b.Drops(Report{Skill: "seo-tags", Severity: "low"}) == nil || b.Drops(Report{Skill: "seo-tags", Severity: "medium"}) != nil ||
		b.Drops(Report{Skill: "axe", Severity: "low"}) != nil {
		t.Fatal("severity filter")
	}
	half := 0.6
	n, err := b.Apply(Change{AddRules: []string{"Only report images wider than 20 px"}, RemoveRules: []string{"A RULE"},
		EscalateBelow: &half, AddIgnore: []Filter{{TitleContains: "Repeated"}}, Reason: "too noisy"})
	if err != nil {
		t.Fatal(err)
	}
	if n.Version != 2 || len(n.Rules) != 1 || n.Rules[0] != "Only report images wider than 20 px" || !n.Escalates(0.5) || n.Escalates(0.7) {
		t.Fatalf("apply: %+v", n)
	}
	if n.Drops(Report{Skill: "double-words", Title: "2 repeated word(s)", Severity: "low"}) == nil {
		t.Fatal("title filter")
	}
	if b.Version != 1 || len(b.Ignore) != 1 {
		t.Fatal("apply changed the original")
	}
	if !strings.Contains(n.Text(), "Ignore reports about \"Repeated\"") {
		t.Fatalf("text:\n%s", n.Text())
	}
	if _, err := b.Apply(Change{AddIgnore: []Filter{{}}}); err == nil {
		t.Fatal("empty filter accepted")
	}
	if _, err := b.Apply(Change{Language: "fr"}); err == nil {
		t.Fatal("unknown language accepted")
	}
}

func TestClipKeepsABroadcastValid(t *testing.T) {
	long := strings.Repeat("বাংলা ", 80) // 480 runes
	rules := make([]string, 25)
	for i := range rules {
		rules[i] = strings.Repeat("ক", i+1) + long // distinct, so none is deduplicated away
	}
	goal, rules, _ := Clip(long+long, rules, nil)
	b := Broadcast{Goal: goal, Rules: rules}
	if err := b.Normalize(); err != nil {
		t.Fatal(err)
	}
	if len(rules) != maxRules || len([]rune(rules[1])) != maxRuleLen {
		t.Fatalf("%d rules, first %d runes", len(rules), len([]rune(rules[1])))
	}
}
