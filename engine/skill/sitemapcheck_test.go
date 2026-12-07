package skill

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func sitemapCell(t *testing.T, raw string) Cell {
	t.Helper()
	var ctx map[string]any
	if err := json.Unmarshal([]byte(raw), &ctx); err != nil {
		t.Fatal(err)
	}
	return Cell{Type: "sitemap", Context: ctx}
}

func TestSitemapCheck(t *testing.T) {
	cell := sitemapCell(t, `{"url": "http://s/sitemap.xml", "found": true, "status": 200,
		"failed_files": [{"url": "http://s/news.xml", "status": 404}],
		"problems": [
			{"url": "http://s/gone.html", "status": 404},
			{"url": "http://s/down.html", "error": "timeout"},
			{"url": "http://s/old.html", "status": 200, "redirects": ["http://s/new.html"]}],
		"blocked": ["http://s/private/a.html"], "other_host": 2}`)
	out, err := sitemapCheck(context.Background(), cell, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := joinTitles(out)
	for _, want := range []string{
		"1 sitemap file(s) could not be read",
		"2 URL(s) in the sitemap answer with an error",
		"1 URL(s) in the sitemap redirect",
		"1 URL(s) in the sitemap are blocked by robots.txt",
		"2 URL(s) in the sitemap are on another host",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	for _, f := range out {
		if strings.HasPrefix(f.Title, "1 URL(s) in the sitemap redirect") && !strings.Contains(f.Evidence[0], "redirects to http://s/new.html") {
			t.Errorf("redirect evidence: %v", f.Evidence)
		}
	}
}

func TestSitemapCheckMissingAndClean(t *testing.T) {
	out, _ := sitemapCheck(context.Background(), sitemapCell(t, `{"url": "http://s/sitemap.xml", "found": false, "status": 404}`), nil)
	if len(out) != 1 || out[0].Title != "No XML sitemap found" {
		t.Fatalf("missing sitemap: %+v", out)
	}
	out, _ = sitemapCheck(context.Background(), sitemapCell(t, `{"url": "http://s/sitemap.xml", "found": false, "status": 500}`), nil)
	if len(out) != 1 || out[0].Title != "The XML sitemap could not be read" {
		t.Fatalf("broken sitemap: %+v", out)
	}
	out, _ = sitemapCheck(context.Background(), sitemapCell(t, `{"url": "http://s/sitemap.xml", "found": true, "status": 200, "listed": 12}`), nil)
	if len(out) != 0 {
		t.Fatalf("clean sitemap: %+v", out)
	}
}

// Page skills never run on the sitemap cell, and the sitemap skill never runs on pages.
func TestSitemapSkillListsItsCellType(t *testing.T) {
	r := NewRegistry()
	s, _ := r.Get("sitemap")
	seo, _ := r.Get("seo-tags")
	if !s.Lists("sitemap") || s.Supports("page") || seo.Lists("sitemap") {
		t.Fatal("cell types are wrong")
	}
}
