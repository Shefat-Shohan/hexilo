package skill

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func page(ctx map[string]any) Cell {
	// Context goes through JSON like a stored cell's, so numbers are float64.
	b, _ := json.Marshal(ctx)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return Cell{CellID: "1", Type: "page", Context: m}
}

func joinTitles(fs []Finding) string {
	var t []string
	for _, f := range fs {
		t = append(t, f.Title)
	}
	return strings.Join(t, " | ")
}

func TestHeadingsCheck(t *testing.T) {
	cases := []struct {
		name, html, want string
	}{
		{"skip after going back up", `<body><h1>A</h1><h2>B</h2><h3>C</h3><h2>D</h2><h4>E</h4></body>`, "skipped (1"},
		{"ok outline", `<body><h1>A</h1><h2>B</h2><h3>C</h3><h2>D</h2></body>`, ""},
		{"skip", `<body><h1>A</h1><h3>C</h3><h4>D</h4><h6>F</h6></body>`, "Heading levels are skipped (2 place(s))"},
		{"empty", `<body><h1>A</h1><h2></h2><h2>  </h2></body>`, "2 empty heading(s)"},
		{"named", `<body><h1><img src=x alt="Logo"></h1><h2 aria-label="Menu"></h2></body>`, ""},
		{"js app", `<body><div id=root></div><script src=a.js></script><h1></h1><h3></h3></body>`, ""},
	}
	for _, c := range cases {
		out, err := headingsCheck(context.Background(), page(map[string]any{"status": 200}), []byte(c.html))
		if err != nil {
			t.Fatal(err)
		}
		got := joinTitles(out)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestImagesCheck(t *testing.T) {
	out, _ := imagesCheck(context.Background(), page(map[string]any{"images": []any{
		map[string]any{"url": "http://s/a.jpg", "status": 200, "bytes": 30 << 10},
		map[string]any{"url": "http://s/b.jpg", "status": 404},
		map[string]any{"url": "http://x/c.jpg", "error": "timeout"},
		map[string]any{"url": "http://s/d.png", "status": 200, "bytes": 1700 << 10, "type": "image/png"},
	}}), nil)
	got := joinTitles(out)
	if !strings.Contains(got, "2 image(s) on this page fail to load") || !strings.Contains(got, "1 image(s) over 500 KB") {
		t.Fatalf("got %q", got)
	}
	if out[1].Severity != "medium" { // over 1 MB
		t.Errorf("severity %s", out[1].Severity)
	}
	none, _ := imagesCheck(context.Background(), page(map[string]any{"images": []any{
		map[string]any{"url": "http://s/a.jpg", "status": 200, "bytes": 30 << 10}}}), nil)
	if len(none) != 0 {
		t.Fatalf("small image reported: %+v", none)
	}
}

func TestRedirectChains(t *testing.T) {
	out, _ := redirectChains(context.Background(), page(map[string]any{"redirected_links": []any{
		map[string]any{"url": "http://s/old", "internal": true, "redirects": []any{"http://s/older", "http://s/new"}},
		map[string]any{"url": "http://s/blog", "internal": true, "redirects": []any{"http://s/blog/"}},         // one hop: fine
		map[string]any{"url": "http://x/a", "internal": false, "redirects": []any{"http://x/b", "http://x/c"}}, // not ours
	}}), nil)
	if joinTitles(out) != "1 link(s) on this page go through 2 or more redirects" {
		t.Fatalf("got %q", joinTitles(out))
	}
	if !strings.Contains(out[0].Evidence[0], "http://s/old → http://s/older → http://s/new (2 redirects)") {
		t.Errorf("evidence %v", out[0].Evidence)
	}
}

const headOK = `<html><head><title>%s</title><meta name="viewport" content="width=device-width">
<meta name="description" content="A description that is long enough to pass the length check."></head>
<body><h1>Hi</h1></body></html>`

func TestSeoTagsSiteFindings(t *testing.T) {
	html := strings.Replace(headOK, "%s", "Coffee guides - Blog", 1)
	cell := page(map[string]any{"status": 200, "url": "http://s/a.html",
		"same_title":      map[string]any{"text": "Coffee guides - Blog", "pages": []any{"http://s/b.html"}},
		"canonical_check": map[string]any{"url": "http://s/gone.html", "status": 404}})
	out, _ := seoTags(context.Background(), cell, []byte(html))
	got := joinTitles(out)
	if !strings.Contains(got, "Title is the same on 1 other page(s)") || !strings.Contains(got, "Canonical URL is broken (HTTP 404)") {
		t.Fatalf("got %q", got)
	}

	// After a fix (a new title), the stored duplicate no longer applies.
	fixed := strings.Replace(headOK, "%s", "Latte art for beginners", 1)
	cell.Context["canonical_check"] = map[string]any{"url": "http://s/a.html", "status": float64(200)}
	out, _ = seoTags(context.Background(), cell, []byte(fixed))
	if got := joinTitles(out); got != "" {
		t.Fatalf("after fix: %q", got)
	}
}

func TestSeoTagsNoindexIntended(t *testing.T) {
	html := strings.Replace(headOK, "%s", "Your cart - Shop", 1)
	html = strings.Replace(html, "</head>", `<meta name="robots" content="noindex"></head>`, 1)
	for url, want := range map[string]bool{
		"http://s/cart.html":            false,
		"http://s/checkout/":            false,
		"http://s/account/orders":       false,
		"http://s/book.html":            true,
		"http://s/products/cartography": true,
	} {
		out, _ := seoTags(context.Background(), page(map[string]any{"status": 200, "url": url}), []byte(html))
		if got := strings.Contains(joinTitles(out), "not to index"); got != want {
			t.Errorf("%s: noindex reported = %v, want %v", url, got, want)
		}
	}
}
