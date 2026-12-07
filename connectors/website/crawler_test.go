package website

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu    sync.Mutex
	paths []string
	times []time.Time
	uas   []string
}

func fixture(t *testing.T) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	files := http.FileServer(http.Dir("testdata/site"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.paths = append(rec.paths, r.Method+" "+r.URL.Path)
		rec.times = append(rec.times, time.Now())
		rec.uas = append(rec.uas, r.UserAgent())
		rec.mu.Unlock()
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func byPath(res *Result, srv string) map[string]*Page {
	m := map[string]*Page{}
	for _, p := range res.Pages {
		m[strings.TrimPrefix(p.URL, srv)] = p
	}
	return m
}

func TestCrawlFixture(t *testing.T) {
	srv, rec := fixture(t)
	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 100})
	if err != nil {
		t.Fatal(err)
	}
	pages := byPath(res, srv.URL)
	var got []string
	for p := range pages {
		got = append(got, p)
	}
	sort.Strings(got)
	want := []string{"/", "/about.html", "/blog/", "/blog/post-1.html", "/products.html"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pages = %v, want %v", got, want)
	}

	// robots.txt: /private/ is never requested, and robots.txt came first.
	for _, p := range rec.paths {
		if strings.Contains(p, "/private/") {
			t.Fatalf("crawler fetched a disallowed URL: %s", p)
		}
	}
	if rec.paths[0] != "GET /robots.txt" || res.Skipped != 1 {
		t.Fatalf("first request %q, skipped %d", rec.paths[0], res.Skipped)
	}
	for _, ua := range rec.uas {
		if ua != UserAgent {
			t.Fatalf("user agent %q", ua)
		}
	}

	bad := func(page string) []string {
		var out []string
		for _, l := range pages[page].BadLinks {
			out = append(out, strings.TrimPrefix(l.URL, srv.URL)+" "+http.StatusText(l.Status))
		}
		sort.Strings(out)
		return out
	}
	if b := bad("/"); len(b) != 1 || b[0] != "/contact.html Not Found" {
		t.Fatalf("home bad links: %v", b)
	}
	if b := bad("/blog/"); len(b) != 1 || !strings.HasPrefix(b[0], "/blog/2023-summer.html") {
		t.Fatalf("blog bad links: %v", b)
	}
	if b := bad("/products.html"); len(b) != 1 || !strings.HasPrefix(b[0], "/products/old-cakes.html") {
		t.Fatalf("products bad links: %v", b)
	}
	if len(pages["/about.html"].BadLinks) != 0 {
		t.Fatalf("about has no broken links: %v", pages["/about.html"].BadLinks)
	}
	// The text file link works and is not a page.
	if pages["/"].Checked < 5 {
		t.Fatalf("home checked only %d links", pages["/"].Checked)
	}

	// Home is linked from every other page: highest demand.
	for path, p := range pages {
		if path != "/" && p.Inlinks >= pages["/"].Inlinks {
			t.Fatalf("%s inlinks %d >= home %d", path, p.Inlinks, pages["/"].Inlinks)
		}
	}
	if pages["/about.html"].Title != "About Acme Bakery" || len(pages["/"].HTML) == 0 {
		t.Fatal("title or html missing")
	}
}

func TestCrawlRateLimit(t *testing.T) {
	srv, rec := fixture(t)
	if _, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 10, MaxPages: 3}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < len(rec.times); i++ {
		if gap := rec.times[i].Sub(rec.times[i-1]); gap < 90*time.Millisecond {
			t.Fatalf("requests %d and %d only %v apart (limit 10/s)", i-1, i, gap)
		}
	}
}

func TestCrawlDelayAndMaxPages(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("User-agent: *\nCrawl-delay: 1\n"))
	})
	var hits []time.Time
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		hits = append(hits, time.Now())
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<a href="/a">a</a><a href="/b">b</a><a href="/c">c</a>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 100, MaxPages: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pages) != 2 {
		t.Fatalf("max pages: got %d", len(res.Pages))
	}
	if len(hits) >= 2 && hits[1].Sub(hits[0]) < 950*time.Millisecond {
		t.Fatalf("crawl-delay ignored: %v", hits[1].Sub(hits[0]))
	}
}

func TestRobots5xxStopsCrawl(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	if _, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true}); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("want robots 503 error, got %v", err)
	}
}

func TestPrivateAddressBlocked(t *testing.T) {
	srv, rec := fixture(t)
	_, err := Crawl(context.Background(), Config{StartURL: srv.URL})
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("want ErrBlockedAddress for %s, got %v", srv.URL, err)
	}
	if len(rec.paths) != 0 {
		t.Fatal("request reached the private server")
	}
}

func TestNormalize(t *testing.T) {
	base := mustParse("https://Example.com:443/blog/post.html")
	cases := map[string]string{
		"../about#team":           "https://example.com/about",
		"HTTP://EXAMPLE.COM:80":   "http://example.com/",
		"?page=2":                 "https://example.com/blog/post.html?page=2",
		"//cdn.example.com/x.css": "https://cdn.example.com/x.css",
	}
	for in, want := range cases {
		if got, err := normalize(in, base); err != nil || got != want {
			t.Errorf("normalize(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, skip := range []string{"mailto:a@b.c", "tel:123", "javascript:void(0)", "#top", ""} {
		if _, err := normalize(skip, base); err == nil {
			t.Errorf("normalize(%q) should be skipped", skip)
		}
	}
}

func TestDigest(t *testing.T) {
	page := []byte(`<html lang="en"><head><title>T</title><meta name="description" content="D"><meta name="robots" content="noindex"><script>var x=1</script></head>
		<body><h1>Hello</h1><h2>A</h2><h4>B</h4><h3></h3><img src=a.png><img src=b.png alt=""><p>Some   text</p><style>p{}</style></body></html>`)
	d := Digest(page, 1000)
	for _, want := range []string{`<html lang="en">`, "<title>T</title>", `<meta name="description" content="D">`, `<meta name="robots" content="noindex">`, "h1: Hello", "h4: B", "h3: (empty)", "IMAGES: 2 (1 without alt", "Hello A B Some text"} {
		if !strings.Contains(d, want) {
			t.Errorf("digest missing %q:\n%s", want, d)
		}
	}
	if strings.Contains(d, "var x") || strings.Contains(d, "p{}") {
		t.Errorf("digest leaked script/style:\n%s", d)
	}
}

// The crawler records what the Phase 1 page bees need: redirect hops,
// images with their size, the canonical URL's status, and duplicate titles.
func TestCrawlRecordsPageChecks(t *testing.T) {
	big := strings.Repeat("x", 600<<10)
	page := func(title, body string) string {
		return `<html><head><title>` + title + `</title></head><body>` + body + `</body></html>`
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(page("Home", `<a href="/a.html">a</a> <a href="/b.html">b</a> <a href="/old">old</a> <a href="/moved">moved</a>
			<img src="/img/ok.jpg"> <img src="/img/big.png"> <img src="/img/missing.jpg"> <img src="data:image/png;base64,AA==">`)))
	})
	html := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(body))
		}
	}
	mux.HandleFunc("/a.html", html(page("Same title", `<link rel="canonical" href="/gone.html">`)))
	mux.HandleFunc("/b.html", html(page("Same  title", "")))
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/older", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/older", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/a.html", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/nowhere", http.StatusFound) })
	mux.HandleFunc("/img/ok.jpg", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("jpg")) })
	mux.HandleFunc("/img/big.png", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte(big))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 200})
	if err != nil {
		t.Fatal(err)
	}
	pages := byPath(res, srv.URL)
	if len(res.Pages) != 3 { // /old leads to /a.html, which is not crawled twice
		t.Fatalf("pages = %v", pages)
	}

	home := pages["/"]
	var chain []string
	for _, r := range home.RedirectedLinks {
		chain = append(chain, strings.TrimPrefix(r.URL, srv.URL)+":"+strings.TrimPrefix(strings.Join(r.Redirects, ","), srv.URL))
	}
	sort.Strings(chain)
	if len(chain) != 2 || !strings.HasPrefix(chain[1], "/old:/older,") || !strings.HasPrefix(chain[0], "/moved:") {
		t.Errorf("redirected links = %v", chain)
	}
	// A link that redirects to a 404 is broken.
	if len(home.BadLinks) != 1 || !strings.HasSuffix(home.BadLinks[0].URL, "/moved") || home.BadLinks[0].Status != 404 {
		t.Errorf("bad links = %+v", home.BadLinks)
	}

	imgs := map[string]LinkResult{}
	for _, r := range home.Images {
		imgs[strings.TrimPrefix(r.URL, srv.URL)] = r
	}
	if len(imgs) != 3 || imgs["/img/missing.jpg"].Status != 404 || imgs["/img/big.png"].Bytes != int64(len(big)) {
		t.Errorf("images = %+v", imgs)
	}

	a := pages["/a.html"]
	if a.CanonicalCheck == nil || a.CanonicalCheck.Status != 404 {
		t.Errorf("canonical check = %+v", a.CanonicalCheck)
	}
	if len(a.SameTitle) != 1 || !strings.HasSuffix(a.SameTitle[0], "/b.html") || len(home.SameTitle) != 0 {
		t.Errorf("same title: a=%v home=%v", a.SameTitle, home.SameTitle)
	}
}
