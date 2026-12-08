package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"hexilo/engine/store"
)

func TestBuildRanksAndGroups(t *testing.T) {
	run := &store.Run{ID: 7, MissionName: "website-health", State: "completed", CostUSD: 0.01, BudgetUSD: 0.5}
	cells := []store.Cell{
		{ID: 1, Key: "https://s/", Demand: 10, State: "issue", Context: map[string]any{"status": 200.0}},
		{ID: 2, Key: "https://s/a", Demand: 3, State: "issue"},
		{ID: 3, Key: "https://s/b", Demand: 1, State: "issue"},
		{ID: 4, Key: "https://s/c", Demand: 0, State: "error"},
	}
	f := func(id, cell int64, sev, title, state string) store.Finding {
		return store.Finding{ID: id, CellID: cell, Skill: "seo-tags", Severity: sev, Title: title, State: state, SuggestedFix: "fix " + title}
	}
	findings := []store.Finding{
		f(1, 1, "low", "Title is too long (88 characters)", "confirmed"),
		f(2, 2, "low", "Title is too long (72 characters)", "confirmed"),
		f(3, 3, "medium", "Page has no meta description", "confirmed"),
		f(4, 2, "medium", "Page has no meta description", "confirmed"),
		f(5, 1, "high", "Page has no title", "confirmed"),
		f(6, 3, "low", "Noise", "rejected"),
		f(7, 3, "medium", "Page has no meta description", "merged"),
		f(8, 99, "high", "orphan", "confirmed"), // unknown cell: ignored
	}
	fixes := []store.Fix{
		{ID: 1, FindingID: 5, Kind: "fix", Action: "edit page head", Apply: "manual", State: "healed"},
		{ID: 2, FindingID: 3, Kind: "fix", Action: "write meta description", Apply: "manual", State: "proposed"},
	}
	r := Build(run, "https://s/", cells, findings, fixes, time.Unix(0, 0))

	if r.Summary.Confirmed != 5 || r.Summary.Rejected != 1 || r.Summary.Merged != 1 || r.Summary.CellErrors != 1 || r.Summary.CellsWithIssue != 3 {
		t.Fatalf("summary: %+v", r.Summary)
	}
	want := []struct {
		title string
		cells int
	}{
		{"Page has no title", 1},
		{"Page has no meta description", 2},
		{"Title is too long (N characters)", 2}, // same count as above but lower severity
	}
	if len(r.FixList) != len(want) {
		t.Fatalf("fix list: %+v", r.FixList)
	}
	for i, w := range want {
		got := r.FixList[i]
		if got.Title != w.title || got.CellCount != w.cells || got.Rank != i+1 {
			t.Errorf("fix %d: got %q x%d rank %d, want %q x%d", i, got.Title, got.CellCount, got.Rank, w.title, w.cells)
		}
	}
	if h := r.Summary.Healing; h.Healed != 1 || h.Waiting != 1 || r.FixList[0].Healed != 1 || r.FixList[0].Occurrences[0].Fix.State != "healed" {
		t.Errorf("healing: %+v, first item healed %d", h, r.FixList[0].Healed)
	}
	if r.FixList[2].Demand != 13 {
		t.Errorf("demand: %v", r.FixList[2].Demand)
	}
	if r.Cells[0].Key != "https://s/" || r.Cells[0].Worst != "high" || r.Cells[0].Findings[0].Severity != "high" {
		t.Errorf("cells order: %+v", r.Cells[0])
	}
}

func TestNormTitle(t *testing.T) {
	if NormTitle("Title  is (88 chars)") != NormTitle("title is (7 chars)") {
		t.Fatal("digits or spacing split a group")
	}
}

func TestFixPackInReport(t *testing.T) {
	run := &store.Run{ID: 7, MissionName: "website-health", State: "completed"}
	cells := []store.Cell{{ID: 1, Key: "https://s/robots.txt", State: "fix_ready"}}
	findings := []store.Finding{{ID: 5, CellID: 1, Skill: "robots-txt", Severity: "low", Title: "robots.txt does not name the sitemap", State: "confirmed"}}
	fixes := []store.Fix{{ID: 9, FindingID: 5, Kind: "fix", Action: "manual fix", Apply: "manual", State: "proposed",
		Pack: []byte(`{"files":[{"name":"robots.txt","label":"Corrected robots.txt","mime":"text/plain","bytes":40}],
			"server":[{"server":"nginx","label":"x","code":"gzip on;"}],"host_message":{"subject":"Hi","body":"<b>body</b>"},"steps":["Upload it"]}`)}}
	r := Build(run, "https://s/", cells, findings, fixes, time.Unix(0, 0))
	if r.Summary.FixPacks != 1 || r.Summary.FixPacksReady != 1 || r.Cells[0].Findings[0].Fix.Pack == nil {
		t.Fatalf("summary: %+v", r.Summary)
	}
	var b bytes.Buffer
	if err := WriteHTML(&b, r); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{`href="/api/fixes/9/files/robots.txt"`, "Nginx: x", "gzip on;", "&lt;b&gt;body&lt;/b&gt;", "<li>Upload it</li>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q", want)
		}
	}
}
