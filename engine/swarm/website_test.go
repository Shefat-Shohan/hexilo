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
heal: { fix: the change to make on your site }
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

	// Every website fix carries a fix pack; internal 404s get redirect rules.
	fixes, err := e.Store.ListFixes(ctx, runID, 0)
	if err != nil || len(fixes) == 0 {
		t.Fatalf("fixes: %v %d", err, len(fixes))
	}
	redirects := false
	for _, f := range fixes {
		if f.Kind == "fix" && len(f.Pack) == 0 {
			t.Fatalf("fix %d (%s) has no pack", f.ID, f.Action)
		}
		redirects = redirects || strings.Contains(string(f.Pack), "Redirect 301 ")
	}
	if !redirects {
		t.Fatal("no redirect rules in any pack")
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

// With the sitemap skill, a crawl makes one sitemap cell; only the sitemap
// skill runs on it. The fixture site has no sitemap.
func TestWebsiteRunSitemapCell(t *testing.T) {
	pool := testPool(t)
	site := httptest.NewServer(http.FileServer(http.Dir(filepath.Join("..", "..", "connectors", "website", "testdata", "site"))))
	defer site.Close()
	src := strings.Replace(websiteMission, "skills: [seo-tags, broken-links]", "skills: [seo-tags, sitemap]", 1)
	reg := testRegistry()
	m, err := mission.Parse([]byte(src), reg)
	if err != nil {
		t.Fatal(err)
	}
	e := startEngine(t, pool, m, &queen.Queen{}, func(e *Engine) {
		e.AllowedHosts = []string{mustHost(t, site.URL)}
		e.CrawlAllowPrivate = true
	})
	ctx := context.Background()
	runID, err := e.StartRun(ctx, RunRequest{Mission: "site", BudgetUSD: -1, URL: site.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	if run := waitDone(t, e.Store, runID); run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, deref(run.Error))
	}
	var sitemapID int64
	if err := pool.QueryRow(ctx, `SELECT id FROM cells WHERE run_id = $1 AND type = 'sitemap' AND key = $2`,
		runID, site.URL+"/sitemap.xml").Scan(&sitemapID); err != nil {
		t.Fatalf("no sitemap cell: %v", err)
	}
	var skills []string
	rows, _ := pool.Query(ctx, `SELECT skill FROM skill_runs WHERE cell_id = $1`, sitemapID)
	for rows.Next() {
		var s string
		rows.Scan(&s)
		skills = append(skills, s)
	}
	rows.Close()
	if len(skills) != 1 || skills[0] != "sitemap" {
		t.Fatalf("skills on the sitemap cell: %v", skills)
	}
	found, _ := e.Store.ListCellFindings(ctx, runID, sitemapID)
	if len(found) != 1 || found[0].Title != "No XML sitemap found" || found[0].State != "confirmed" {
		t.Fatalf("sitemap findings: %+v", found)
	}
	var onPages int
	pool.QueryRow(ctx, `SELECT count(*) FROM skill_runs r JOIN cells c ON c.id = r.cell_id WHERE c.run_id = $1 AND c.type = 'page' AND r.skill = 'sitemap'`, runID).Scan(&onPages)
	if onPages != 0 {
		t.Fatalf("sitemap skill ran on %d pages", onPages)
	}
}
