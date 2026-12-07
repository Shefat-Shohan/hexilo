package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/report"
	"hexilo/engine/store"
)

const websiteMission = `
mission: site
source:
  type: website
  max_pages: 20
  rate_per_second: 10
  check_external: false
cell: page
priority: inlinks
skills: [seo-tags, broken-links]
bees: 4
verify: { mode: rules }
`

// TestWebsiteRunEndToEnd crawls the fixture site and checks the ranked report.
func TestWebsiteRunEndToEnd(t *testing.T) {
	pool := testPool(t)
	site := httptest.NewServer(http.FileServer(http.Dir(filepath.Join("..", "..", "connectors", "website", "testdata", "site"))))
	defer site.Close()
	host := mustHost(t, site.URL)

	m, err := mission.Parse([]byte(websiteMission), testRegistry())
	if err != nil {
		t.Fatal(err)
	}
	e := startEngine(t, pool, m, &queen.Queen{}, func(e *Engine) {
		e.AllowedHosts = []string{host}
		e.CrawlAllowPrivate = true // httptest listens on 127.0.0.1
	})
	ctx := context.Background()

	// Refused before anything is queued.
	if _, err := e.StartRun(ctx, RunRequest{Mission: "site", BudgetUSD: -1}); !errors.Is(err, ErrInvalidRun) {
		t.Fatalf("missing url: %v", err)
	}
	if _, err := e.StartRun(ctx, RunRequest{Mission: "site", BudgetUSD: -1, URL: "https://not-allowed.example"}); !errors.Is(err, ErrInvalidRun) {
		t.Fatalf("host not allowed: %v", err)
	}

	runID, err := e.StartRun(ctx, RunRequest{Mission: "site", BudgetUSD: -1, URL: site.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	run := waitDone(t, e.Store, runID)
	if run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, deref(run.Error))
	}

	cells, _ := e.Store.ListCells(ctx, runID)
	var keys []string
	for _, c := range cells {
		keys = append(keys, strings.TrimPrefix(c.Key, site.URL))
	}
	// 5 HTML pages answer 200; robots.txt hides /private/, 404s and the .txt are not cells.
	if len(cells) != 5 {
		t.Fatalf("cells: %v", keys)
	}
	for _, k := range keys {
		if strings.Contains(k, "private") || strings.Contains(k, "contact") || strings.HasSuffix(k, ".txt") {
			t.Fatalf("unexpected cell %q", k)
		}
	}

	r, err := e.Report(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Target != site.URL+"/" || r.Summary.Cells != 5 {
		t.Fatalf("report header: %+v", r.Summary)
	}
	var broken, noTitle *report.FixItem
	for i := range r.FixList {
		f := &r.FixList[i]
		switch {
		case f.Skill == "broken-links":
			if broken == nil {
				broken = f
			}
		case f.Title == "Page has no title":
			noTitle = f
		}
	}
	if broken == nil || broken.Severity != "high" {
		t.Fatalf("no high broken-links fix: %+v", r.FixList)
	}
	if noTitle == nil || noTitle.CellCount != 1 || !strings.HasSuffix(noTitle.Occurrences[0].Cell, "/products.html") {
		t.Fatalf("missing title fix: %+v", noTitle)
	}
	if r.FixList[0].Severity != "high" {
		t.Fatalf("fix list not ranked by severity: %+v", r.FixList[0])
	}
	// Three internal 404s across three pages.
	var dead []string
	for _, f := range r.FixList {
		if f.Skill == "broken-links" {
			for _, o := range f.Occurrences {
				dead = append(dead, o.Evidence...)
			}
		}
	}
	joined := strings.Join(dead, " ")
	for _, want := range []string{"/contact.html", "/products/old-cakes.html", "/blog/2023-summer.html"} {
		if !strings.Contains(joined, want) {
			t.Errorf("broken link %s not reported (evidence: %v)", want, dead)
		}
	}

	// The report was also saved to storage.
	rc, err := e.Files.Get(ctx, ReportKey(runID))
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	var saved report.Report
	if err := json.Unmarshal(b, &saved); err != nil || saved.RunID != runID || len(saved.FixList) != len(r.FixList) {
		t.Fatalf("saved report: %v %d fixes", err, len(saved.FixList))
	}
}

func mustHost(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Hostname()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
