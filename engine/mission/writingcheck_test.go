package mission_test

import (
	"os"
	"testing"

	"hexilo/engine/aiskill"
	"hexilo/engine/mission"
	"hexilo/engine/skill"
)

// The v0.3 demo mission and its role-card skill load (model skills need no Docker).
func TestWritingCheckLoads(t *testing.T) {
	r := skill.NewRegistry()
	aiskill.Register(r, nil)
	if err := r.LoadManifestsOf("../../skills", skill.RunnerModel); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../../missions/writing-check.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := mission.Parse(b, r)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Source.Cells) != 40 || m.Broadcast == nil || m.Broadcast.EscalateBelow != 0.6 {
		t.Fatalf("cells %d, broadcast %+v", len(m.Source.Cells), m.Broadcast)
	}
	s, ok := r.Get("text-clarity")
	if !ok || s.Brain() != "bee" || len(s.RoleCard.Examples) != 2 {
		t.Fatalf("text-clarity: %+v", s)
	}
}

// The Phase 4 mission loads: an image source whose skills check the page.
func TestImageToWebsiteLoads(t *testing.T) {
	r := skill.NewRegistry()
	b, err := os.ReadFile("../../missions/image-to-website.yaml")
	if err != nil {
		t.Fatal(err)
	}
	m, err := mission.Parse(b, r)
	if err != nil {
		t.Fatal(err)
	}
	if m.Source.Type != "image" || m.Source.MatchTarget != 0.85 || m.Source.MaxRounds != 4 || m.Cell != "section" {
		t.Fatalf("source %+v cell %q", m.Source, m.Cell)
	}
	if _, err := m.WithImage("upload:abc", "a coffee shop"); err != nil {
		t.Fatal(err)
	}
}
