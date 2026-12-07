package skill

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixturePage(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "connectors", "website", "testdata", "site", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func titles(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Title)
	}
	return out
}

func TestSEOTagsFixtures(t *testing.T) {
	ok := Cell{Context: map[string]any{"status": 200.0}}
	cases := map[string][]string{
		"index.html":       nil, // clean page: no findings
		"about.html":       {"Page has no meta description", "Page has 2 h1 headings"},
		"products.html":    {"Page has no title", "Page tells search engines not to index it"},
		"blog/post-1.html": {"Title is too long (88 characters)", "No mobile viewport tag"},
	}
	for page, want := range cases {
		t.Run(page, func(t *testing.T) {
			got, err := seoTags(context.Background(), ok, fixturePage(t, page))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Join(titles(got), "|") != strings.Join(want, "|") {
				t.Fatalf("got %q\nwant %q", titles(got), want)
			}
			if _, err := Normalize("seo-tags", got); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSEOTagsIgnoresSVGTitleAndErrorPages(t *testing.T) {
	page := []byte(`<html><head><meta name="viewport" content="width=device-width"><meta name="description" content="A perfectly reasonable description of this page that is long enough to pass."></head>
		<body><svg><title>icon</title></svg><h1>x</h1></body></html>`)
	got, _ := seoTags(context.Background(), Cell{Context: map[string]any{}}, page)
	if len(got) != 1 || got[0].Title != "Page has no title" {
		t.Fatalf("svg title counted as page title: %q", titles(got))
	}
	got, _ = seoTags(context.Background(), Cell{Context: map[string]any{"status": 404.0}}, page)
	if len(got) != 0 {
		t.Fatalf("error page judged: %q", titles(got))
	}
}

func TestBrokenLinks(t *testing.T) {
	cell := Cell{Context: map[string]any{"bad_links": []any{
		map[string]any{"url": "https://site/gone", "status": 404.0, "internal": true},
		map[string]any{"url": "https://other/old", "status": 410.0, "internal": false},
		map[string]any{"url": "https://slow.example", "error": "timeout", "internal": false},
		map[string]any{"url": "https://linkedin.com/x", "status": 999.0, "internal": false},
	}}}
	got, err := brokenLinks(context.Background(), cell, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("got %q", titles(got))
	}
	if got[0].Severity != "high" || got[0].Confidence != 0.97 || len(got[0].Evidence) != 2 {
		t.Fatalf("404 finding: %+v", got[0])
	}
	if got[1].Confidence != 0.6 || got[2].Confidence != 0.3 {
		t.Fatalf("soft/blocked confidences: %v %v", got[1].Confidence, got[2].Confidence)
	}
	if none, _ := brokenLinks(context.Background(), Cell{Context: map[string]any{}}, nil); len(none) != 0 {
		t.Fatal("findings without bad links")
	}
}

func TestSEOTagsJavaScriptApp(t *testing.T) {
	page := []byte(`<!doctype html><html lang="en"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width">
		<title>Equidesk - Facility Management System</title><script type="module" src="/assets/index.js"></script></head>
		<body><div id="root"></div></body></html>`)
	got, err := seoTags(context.Background(), Cell{Context: map[string]any{"status": 200.0}}, page)
	if err != nil {
		t.Fatal(err)
	}
	// The h1 is rendered by React, so it is not judged; the missing description is real.
	if strings.Join(titles(got), "|") != "Page has no meta description" {
		t.Fatalf("got %q", titles(got))
	}
	if ev := got[0].Evidence; len(ev) != 1 || !strings.Contains(ev[0], "JavaScript") {
		t.Fatalf("evidence: %q", ev)
	}
}

func TestSEOTagsEmptyDescription(t *testing.T) {
	page := []byte(`<html><head><meta name="viewport" content="width=device-width"><title>Celebration cakes | Bakery</title>
		<meta name="description" content=""></head><body><h1>Cakes</h1></body></html>`)
	got, err := seoTags(context.Background(), Cell{Context: map[string]any{"status": 200.0}}, page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(titles(got), "|") != "Page has an empty meta description" || got[0].Evidence[0] != `<meta name="description" content="">` {
		t.Fatalf("got %+v", got)
	}
}
