package website

import (
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// The crawler reads the sitemaps robots.txt names (an index, a gzipped
// child), crawls a page only the sitemap knows about, and records listed
// URLs that fail, redirect or are blocked.
func TestCrawlReadsSitemap(t *testing.T) {
	var base string
	page := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte("<html><head><title>t</title></head><body>" + body + "</body></html>"))
		}
	}
	urlset := func(paths ...string) string {
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
		for _, p := range paths {
			b.WriteString("<url><loc>" + p + "</loc></url>")
		}
		return b.String() + "</urlset>"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("User-agent: *\nDisallow: /private/\n\nSitemap: " + base + "/sitemap-index.xml\n"))
	})
	mux.HandleFunc("/sitemap-index.xml", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`<sitemapindex><sitemap><loc>` + base + `/pages.xml</loc></sitemap>
			<sitemap><loc>` + base + `/more.xml.gz</loc></sitemap>
			<sitemap><loc>` + base + `/missing.xml</loc></sitemap>
			<sitemap><loc>https://cdn.example.invalid/other.xml</loc></sitemap></sitemapindex>`))
	})
	mux.HandleFunc("/pages.xml", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(urlset(base+"/", base+"/orphan.html", base+"/gone.html", base+"/old.html", base+"/private/x.html",
			"https://elsewhere.example.invalid/a.html")))
	})
	mux.HandleFunc("/more.xml.gz", func(w http.ResponseWriter, _ *http.Request) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		zw.Write([]byte(urlset(base + "/deep.html")))
		zw.Close()
		w.Write(buf.Bytes())
	})
	mux.HandleFunc("/{$}", page(`<a href="/linked.html">linked</a>`))
	mux.HandleFunc("/linked.html", page("linked"))
	mux.HandleFunc("/orphan.html", page("only the sitemap links here"))
	mux.HandleFunc("/deep.html", page("deep"))
	mux.HandleFunc("/old.html", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/linked.html", http.StatusMovedPermanently)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	base = srv.URL

	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 500})
	if err != nil {
		t.Fatal(err)
	}
	var crawled []string
	for _, p := range res.Pages {
		crawled = append(crawled, strings.TrimPrefix(p.URL, base))
	}
	for _, want := range []string{"/", "/linked.html", "/orphan.html", "/deep.html"} {
		if !slices.Contains(crawled, want) {
			t.Errorf("%s not crawled; crawled %v", want, crawled)
		}
	}
	sm := res.Sitemap
	if sm == nil || !sm.Found || sm.URL != base+"/sitemap-index.xml" {
		t.Fatalf("sitemap: %+v", sm)
	}
	if len(sm.Files) != 3 || sm.OtherHost != 1 || len(sm.Skipped) != 1 {
		t.Errorf("files %v, other host %d, skipped %v", sm.Files, sm.OtherHost, sm.Skipped)
	}
	if len(sm.Failed) != 1 || !strings.HasSuffix(sm.Failed[0].URL, "/missing.xml") || sm.Failed[0].Status != 404 {
		t.Errorf("failed files: %+v", sm.Failed)
	}
	if len(sm.Blocked) != 1 || !strings.HasSuffix(sm.Blocked[0], "/private/x.html") {
		t.Errorf("blocked: %v", sm.Blocked)
	}
	problems := map[string]LinkResult{}
	for _, p := range sm.Problems {
		problems[strings.TrimPrefix(p.URL, base)] = p
	}
	if p, ok := problems["/gone.html"]; !ok || p.Status != 404 {
		t.Errorf("gone.html: %+v", problems)
	}
	if p, ok := problems["/old.html"]; !ok || len(p.Redirects) == 0 {
		t.Errorf("old.html should be listed as redirecting: %+v", problems)
	}
	if len(problems) != 2 {
		t.Errorf("problems: %+v", problems)
	}
}

// Without a Sitemap: line, /sitemap.xml is tried; a 404 is recorded.
func TestCrawlNoSitemap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><body>home</body></html>"))
	}))
	defer srv.Close()
	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 500})
	if err != nil {
		t.Fatal(err)
	}
	if sm := res.Sitemap; sm == nil || sm.Found || sm.Status != 404 || sm.URL != srv.URL+"/sitemap.xml" {
		t.Fatalf("sitemap: %+v", sm)
	}
	sm, err := ReadSitemap(context.Background(), Config{StartURL: srv.URL + "/page", AllowPrivate: true, RatePerSecond: 500})
	if err != nil || sm.Found || sm.Status != 404 {
		t.Fatalf("ReadSitemap: %+v, %v", sm, err)
	}
}

func TestParseSitemapRejectsOtherXML(t *testing.T) {
	if _, _, err := parseSitemap([]byte("<rss><channel/></rss>")); err == nil {
		t.Fatal("an RSS feed is not a sitemap")
	}
}
