package fixpack

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
)

func build(in Input, d Deps) *Pack {
	if in.URL == "" {
		in.URL = "https://shop.test/a/page.html"
	}
	return Build(context.Background(), in, d)
}

func TestEveryFindingHasSteps(t *testing.T) {
	for _, skill := range []string{"seo-tags", "headings", "images", "broken-links", "unknown-skill", "axe"} {
		p := build(Input{Skill: skill, Title: "Something odd"}, Deps{})
		if len(p.Steps) == 0 {
			t.Fatalf("%s: no steps", skill)
		}
	}
	p := build(Input{Skill: "seo-tags", Title: "Odd", SuggestedFix: "Do the thing"}, Deps{})
	if p.Steps[0] != "Do the thing" || p.Ready() {
		t.Fatalf("fallback: %+v", p)
	}
}

func TestSEOTags(t *testing.T) {
	page := []byte(`<html><head><title>Home</title><meta name="robots" content="noindex, follow"></head><body><h1>A</h1><h1>B <em>x</em></h1></body></html>`)
	p := build(Input{Skill: "seo-tags", Title: "Title is very short (4 characters)", Content: page,
		Written: map[string]string{"title": "Fresh bread & cakes | Bakery"}}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Replace != "<title>Home</title>" || p.HTML[0].Code != "<title>Fresh bread &amp; cakes | Bakery</title>" {
		t.Fatalf("title: %+v", p.HTML)
	}

	p = build(Input{Skill: "seo-tags", Title: "Page tells search engines not to index it", Content: page,
		Evidence: []string{`meta noindex, follow`, "X-Robots-Tag header: noindex"}}, Deps{})
	if len(p.Server) != 2 || len(p.HTML) != 1 || !strings.Contains(p.HTML[0].Replace, `name="robots"`) {
		t.Fatalf("noindex: %+v", p)
	}

	p = build(Input{Skill: "seo-tags", Title: "Page has 2 h1 headings", Content: page}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Code != "<h2>B <em>x</em></h2>" {
		t.Fatalf("h1: %+v", p.HTML)
	}

	p = build(Input{Skill: "seo-tags", Title: "No mobile viewport tag"}, Deps{})
	if !p.Ready() {
		t.Fatal("viewport")
	}
}

func TestHeadings(t *testing.T) {
	p := build(Input{Skill: "headings", Title: "Heading levels are skipped (1 place(s))",
		Evidence: []string{`h2 "Gear" is followed by h4 "Rain \"shell\" jackets"`}}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Code != "<h3>Rain &quot;shell&quot; jackets</h3>" || p.HTML[0].Replace != "<h4>Rain &quot;shell&quot; jackets</h4>" {
		t.Fatalf("%+v", p.HTML)
	}
}

func TestBrokenLinks(t *testing.T) {
	page := []byte(`<a href="../products/blue-mug.html">mug</a>`)
	p := build(Input{Skill: "broken-links", Title: "2 link(s) on this page return 404", Content: page,
		URL:   "https://shop.test/a/page.html",
		Pages: []string{"https://shop.test/", "https://shop.test/products/mug.html", "https://shop.test/about.html"},
		Evidence: []string{
			"https://shop.test/products/blue-mug.html → HTTP 404 (internal)",
			"https://other.test/x → HTTP 404 (external)",
		}}, Deps{})
	if len(p.Server) != 2 || !strings.Contains(p.Server[0].Code, "Redirect 301 /products/blue-mug.html /products/mug.html") ||
		!strings.Contains(p.Server[1].Code, "location = /products/blue-mug.html { return 301 /products/mug.html; }") {
		t.Fatalf("rules: %+v", p.Server)
	}
	if len(p.HTML) != 1 || p.HTML[0].Replace != `href="../products/blue-mug.html"` || p.HTML[0].Code != `href="/products/mug.html"` {
		t.Fatalf("html: %+v", p.HTML)
	}

	p = build(Input{Skill: "broken-links", Title: "1 link(s) on this page fail or time out",
		Evidence: []string{"https://shop.test/quote/ → HTTP 500 (internal)"}}, Deps{})
	if p.HostMessage == nil || !strings.Contains(p.HostMessage.Body, "https://shop.test/quote/ → HTTP 500") {
		t.Fatalf("host: %+v", p.HostMessage)
	}
}

func TestRedirectChains(t *testing.T) {
	page := []byte(`<a href="/old">x</a>`)
	p := build(Input{Skill: "redirect-chains", Title: "1 link(s) on this page go through 2 or more redirects", Content: page,
		Evidence: []string{"https://shop.test/old → https://shop.test/older → https://shop.test/new (2 redirects)"}}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Replace != `href="/old"` || p.HTML[0].Code != `href="/new"` {
		t.Fatalf("html: %+v", p.HTML)
	}
	if !strings.Contains(p.Server[0].Code, "Redirect 301 /older /new\nRedirect 301 /old /new") {
		t.Fatalf("rules: %s", p.Server[0].Code)
	}
}

func TestHostMessages(t *testing.T) {
	for _, title := range []string{"HTTPS certificate expires in 5 day(s)", "HTTPS certificate is not valid", "Site uses an outdated TLS version (TLS 1.0)"} {
		p := build(Input{Skill: "ssl", Title: title, Evidence: []string{"shop.test: x"}}, Deps{})
		if p.HostMessage == nil || !strings.Contains(p.HostMessage.Subject, "(shop.test)") || !strings.Contains(p.HostMessage.Body, "- shop.test: x") {
			t.Fatalf("%s: %+v", title, p.HostMessage)
		}
	}
	p := build(Input{Skill: "speed", Title: "Server is slow to answer (1.4 s to the first byte)"}, Deps{})
	if p.HostMessage == nil || len(p.Server) != 2 {
		t.Fatalf("speed: %+v", p)
	}
	p = build(Input{Skill: "https", Title: "Page is not served over HTTPS"}, Deps{})
	if p.HostMessage == nil || !strings.Contains(p.Server[0].Code, "RewriteCond %{HTTPS} off") {
		t.Fatalf("https: %+v", p)
	}
}

func TestMixedContent(t *testing.T) {
	page := []byte(`<script src="http://cdn.test/a.js"></script>`)
	p := build(Input{Skill: "https", Title: "1 insecure (http://) script(s), style(s) or frame(s) on an HTTPS page", Content: page,
		Evidence: []string{"script http://cdn.test/a.js"}}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Replace != "http://cdn.test/a.js" || p.HTML[0].Code != "https://cdn.test/a.js" {
		t.Fatalf("%+v", p.HTML)
	}
}

type saved map[string][]byte

func (s saved) save(_ context.Context, name string, data []byte) error {
	s[name] = data
	return nil
}

func TestRobots(t *testing.T) {
	body := "Disallow: /tmp/\nUser-agent: *\nDissallow: /drafts/\nDisallow: /assets/\nCrawl-delay: 30\nNoindex: /x\n"
	files := saved{}
	p := build(Input{Skill: "robots-txt", Title: "robots.txt has 2 line(s) crawlers ignore", URL: "https://shop.test/robots.txt",
		Content: []byte(body), Context: map[string]any{
			"status": 200.0, "unknown": []any{"Dissallow: /drafts/", "Noindex: /x"}, "orphans": []any{"Disallow: /tmp/"},
			"blocked_assets": []any{"https://shop.test/assets/site.css"}, "crawl_delay": 30.0,
		}}, Deps{Save: files.save})
	got := string(files["robots.txt"])
	want := "User-agent: *\nDisallow: /tmp/\nUser-agent: *\nAllow: /assets/site.css\nDisallow: /drafts/\nDisallow: /assets/\n" +
		"# Crawl-delay: 30  (Google ignores Crawl-delay; long delays slow other crawlers down)\n# Noindex: /x  (crawlers ignore this line)\n\n" +
		"Sitemap: https://shop.test/sitemap.xml\n"
	if got != want {
		t.Fatalf("robots.txt:\n%s\nwant:\n%s", got, want)
	}
	if len(p.Files) != 1 || p.Files[0].Name != "robots.txt" || len(p.Steps) < 5 {
		t.Fatalf("pack: %+v", p)
	}
}

func TestSitemap(t *testing.T) {
	body := `<urlset><url><loc>https://shop.test/</loc></url><url><loc>https://shop.test/gone</loc></url>` +
		`<url><loc>https://shop.test/old</loc></url><url><loc>https://other.test/x</loc></url></urlset>`
	files := saved{}
	build(Input{Skill: "sitemap", Title: "1 URL(s) in the sitemap answer with an error", URL: "https://shop.test/sitemap.xml",
		Content: []byte(body), Pages: []string{"https://shop.test/", "https://shop.test/new", "https://shop.test/about?a=1&b=2"},
		Context: map[string]any{"problems": []any{
			map[string]any{"url": "https://shop.test/gone", "status": 404.0},
			map[string]any{"url": "https://shop.test/old", "status": 200.0, "redirects": []any{"https://shop.test/new"}},
		}}}, Deps{Save: files.save})
	got := string(files["sitemap.xml"])
	for _, want := range []string{"<loc>https://shop.test/</loc>", "<loc>https://shop.test/new</loc>", "<loc>https://shop.test/about?a=1&amp;b=2</loc>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %s in\n%s", want, got)
		}
	}
	if strings.Contains(got, "gone") || strings.Contains(got, "other.test") || strings.Count(got, "/new<") != 1 {
		t.Fatalf("sitemap:\n%s", got)
	}
}

func TestOptimiseImages(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 3000, 2000))
	for x := 0; x < 3000; x++ {
		for y := 0; y < 2000; y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	var big bytes.Buffer
	if err := jpeg.Encode(&big, img, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	files := saved{}
	page := []byte(`<img src="/img/hero.jpg" width="800">`)
	p := build(Input{Skill: "images", Title: "1 image(s) over 500 KB", URL: "https://shop.test/", Content: page,
		Evidence: []string{"https://shop.test/img/hero.jpg: 2.1 MB (image/jpeg)"}},
		Deps{Save: files.save,
			FetchImage: func(context.Context, string) ([]byte, string, error) { return big.Bytes(), "image/jpeg", nil },
			WebP:       func(_ context.Context, b []byte, _ int) ([]byte, error) { return b[:len(b)/2], nil }})
	if len(p.Files) != 2 || p.Files[0].Name != "hero.jpg" || p.Files[1].Name != "hero.webp" {
		t.Fatalf("files: %+v", p.Files)
	}
	small, _, err := image.Decode(bytes.NewReader(files["hero.jpg"]))
	if err != nil || small.Bounds().Dx() != 1600 || p.Files[0].Bytes >= big.Len() {
		t.Fatalf("optimised: %v %v", small.Bounds(), err)
	}
	if len(p.HTML) != 1 || !strings.Contains(p.HTML[0].Code, `<source srcset="/img/hero.webp" type="image/webp">`) {
		t.Fatalf("picture: %+v", p.HTML)
	}
}

func TestAISuggestions(t *testing.T) {
	p := build(Input{Skill: "alt-text", Title: "Suggested alt text for 1 image(s) without it",
		SuggestedFix: "Add the alt attribute:\n<img src=\"/a.jpg\" alt=\"A loaf\">"}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Label != "Image with alt text" {
		t.Fatalf("%+v", p.HTML)
	}
	p = build(Input{Skill: "thin-content", Title: "Page content is nearly the same as another page",
		Evidence: []string{"https://shop.test/b: 92% of phrases in common", "same text"}}, Deps{})
	if len(p.HTML) != 1 || p.HTML[0].Code != `<link rel="canonical" href="https://shop.test/b">` {
		t.Fatalf("%+v", p.HTML)
	}
}

func TestClosest(t *testing.T) {
	pages := []string{"https://s.test/", "https://s.test/blog/rain-gear.html", "https://s.test/blog/boots.html"}
	if got := closest("https://s.test/blog/rain-gear-2019.html", pages); got != "https://s.test/blog/rain-gear.html" {
		t.Fatal(got)
	}
	if got := closest("https://s.test/zzz", pages); got != "" {
		t.Fatal(got)
	}
}
