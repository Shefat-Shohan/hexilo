package website

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const shell = `<!doctype html><html><head><title>App</title><script type="module" src="/main.js"></script></head><body><div id="root"></div></body></html>`

// spa serves the same empty shell for every path, like a React app.
func spa(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			fmt.Fprint(w, "User-agent: *\nDisallow: /admin\n")
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, shell)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// fakeRenderer "runs the JavaScript": each page gets an h1 and links.
type fakeRenderer struct {
	mu      sync.Mutex
	batches [][]string
	fail    bool
	offsite string // final URL to report for /away
}

func (f *fakeRenderer) Render(_ context.Context, urls []string, _ time.Duration) ([]Rendered, error) {
	f.mu.Lock()
	f.batches = append(f.batches, urls)
	f.mu.Unlock()
	if f.fail {
		return nil, errors.New("browser crashed")
	}
	var out []Rendered
	for _, u := range urls {
		final := u
		if strings.HasSuffix(u, "/away") && f.offsite != "" {
			final = f.offsite
		}
		body := fmt.Sprintf(`<html><head><title>Rendered %s</title></head><body><h1>Hello</h1>
			<a href="/about">About</a> <a href="/pricing">Pricing</a> <a href="/admin">Admin</a> <a href="/away">Away</a></body></html>`, u)
		out = append(out, Rendered{URL: u, FinalURL: final, Status: 200, HTML: []byte(body)})
	}
	return out, nil
}

func TestLooksJSRendered(t *testing.T) {
	if !LooksJSRendered([]byte(shell)) {
		t.Fatal("app shell not detected")
	}
	if LooksJSRendered([]byte(`<html><body><script>x()</script><p>A normal page with plenty of visible text for readers to enjoy here.</p></body></html>`)) {
		t.Fatal("normal page detected as shell")
	}
	if LooksJSRendered([]byte(`<html><body></body></html>`)) {
		t.Fatal("empty page without scripts detected as shell")
	}
}

func TestCrawlRendersJavaScriptApp(t *testing.T) {
	srv := spa(t)
	r := &fakeRenderer{offsite: "https://elsewhere.example/"}
	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 50, Renderer: r})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Rendered || res.RenderError != "" {
		t.Fatalf("rendered=%v err=%q", res.Rendered, res.RenderError)
	}
	var got []string
	for _, p := range res.Pages {
		got = append(got, strings.TrimPrefix(p.URL, srv.URL))
		if strings.HasSuffix(p.URL, "/away") {
			if p.Rendered {
				t.Fatal("page that navigated off-site kept the off-site DOM")
			}
		} else if !p.Rendered || !strings.Contains(string(p.HTML), "<h1>") {
			t.Fatalf("%s not rendered", p.URL)
		}
	}
	// Links come from the rendered DOM; /admin is disallowed by robots.txt.
	if strings.Join(got, " ") != "/ /about /pricing /away" {
		t.Fatalf("pages: %v", got)
	}
	if res.Skipped != 1 {
		t.Fatalf("robots skipped %d, want 1", res.Skipped)
	}
	// One batch per depth level, never the disallowed URL.
	if len(r.batches) != 2 || len(r.batches[0]) != 1 || len(r.batches[1]) != 3 {
		t.Fatalf("batches: %v", r.batches)
	}
	for _, b := range r.batches {
		for _, u := range b {
			if strings.HasSuffix(u, "/admin") {
				t.Fatal("disallowed URL sent to the renderer")
			}
		}
	}
}

func TestCrawlRenderModes(t *testing.T) {
	srv := spa(t)
	// never: plain HTML, the shell has no links.
	r := &fakeRenderer{}
	res, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, Render: RenderNever, Renderer: r})
	if err != nil || len(res.Pages) != 1 || res.Rendered || len(r.batches) != 0 {
		t.Fatalf("never: %v pages=%d rendered=%v batches=%d", err, len(res.Pages), res.Rendered, len(r.batches))
	}
	// auto on a normal site: no rendering.
	site, _ := fixture(t)
	r = &fakeRenderer{}
	res, err = Crawl(context.Background(), Config{StartURL: site.URL, AllowPrivate: true, RatePerSecond: 50, Renderer: r})
	if err != nil || res.Rendered || len(r.batches) != 0 {
		t.Fatalf("auto on HTML site rendered: %v %v", err, r.batches)
	}
	// A failing renderer: the crawl finishes with plain HTML and says why.
	r = &fakeRenderer{fail: true}
	res, err = Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, Renderer: r})
	if err != nil || res.Rendered || !strings.Contains(res.RenderError, "crashed") || len(res.Pages) != 1 || len(r.batches) != 1 {
		t.Fatalf("failing renderer: %v %+v batches=%d", err, res, len(r.batches))
	}
}
