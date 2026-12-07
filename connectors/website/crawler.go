// Package website is the website connector: a polite crawler that turns a
// site into page cells, plus a link checker for the broken-links skill.
//
// Politeness and safety:
//   - robots.txt is fetched first and obeyed (our user agent, then "*");
//     a 5xx robots.txt means "do not crawl" (Google's rule)
//   - one request at a time per host, at most RatePerSecond, and never faster
//     than the site's Crawl-delay
//   - only the start URL's host is crawled; other hosts are only link-checked
//   - private, loopback and link-local addresses are refused unless allowed
//   - page bodies are capped; only HTML pages become cells
package website

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/temoto/robotstxt"
	"golang.org/x/net/html"
)

// UserAgent identifies the crawler to site owners.
const UserAgent = "SwarmHealthBot/0.1"

// Config controls one crawl.
type Config struct {
	StartURL      string
	MaxPages      int     // pages to fetch (default 50)
	MaxDepth      int     // link hops from the start URL (0 = default 3)
	RatePerSecond float64 // requests per second per host (default 1)
	CheckExternal bool    // also check links to other hosts
	MaxLinkChecks int     // cap on extra link checks (default 500)
	SkipLinks     bool    // don't check links at all (a re-check that doesn't need them)
	AllowPrivate  bool    // allow private/loopback targets (local testing only)
	Timeout       time.Duration
	MaxBodyBytes  int64

	// Render: auto (default), always or never. Needs a Renderer; without
	// one, pages are read as plain HTML.
	Render   string
	Renderer Renderer
}

func (c *Config) defaults() {
	if c.MaxPages <= 0 {
		c.MaxPages = 50
	}
	if c.MaxDepth <= 0 { // 0 means "default"; use MaxPages 1 to fetch only the start page
		c.MaxDepth = 3
	}
	if c.RatePerSecond <= 0 {
		c.RatePerSecond = 1
	}
	if c.MaxLinkChecks <= 0 {
		c.MaxLinkChecks = 500
	}
	if c.Timeout <= 0 {
		c.Timeout = 20 * time.Second
	}
	if c.MaxBodyBytes <= 0 {
		c.MaxBodyBytes = 5 << 20
	}
}

// Page is one fetched HTML page.
type Page struct {
	URL      string // final URL after same-host redirects
	Status   int
	Depth    int
	FetchMS  int64
	HTML     []byte
	Links    []string // absolute, normalized, deduplicated http(s) links found on the page
	Inlinks  int      // pages in this crawl that link here
	Title    string
	BadLinks []LinkResult
	Checked  int  // links on this page with a known status
	Rendered bool // HTML and links come from a browser, after JavaScript ran
}

// LinkResult is the outcome of checking one URL.
type LinkResult struct {
	URL      string `json:"url"`
	Status   int    `json:"status,omitempty"`
	Error    string `json:"error,omitempty"`
	Internal bool   `json:"internal"`
}

// Bad reports whether the link is broken or unreachable.
func (l LinkResult) Bad() bool { return l.Error != "" || l.Status >= 400 }

// Result is a finished crawl.
type Result struct {
	Pages        []*Page
	Skipped      int // URLs disallowed by robots.txt
	LinksChecked int
	Duration     time.Duration
	Rendered     bool   // pages were rendered in a browser
	RenderError  string // why rendering failed, if it did
}

// Crawl fetches the site breadth-first and checks the links it finds.
func Crawl(ctx context.Context, cfg Config) (*Result, error) {
	cfg.defaults()
	start, err := normalize(cfg.StartURL, nil)
	if err != nil {
		return nil, fmt.Errorf("website: start url: %w", err)
	}
	su, _ := url.Parse(start)
	c := &crawler{
		cfg:     cfg,
		host:    su.Host,
		client:  newHTTPClient(cfg.Timeout, cfg.AllowPrivate),
		status:  map[string]LinkResult{},
		lastHit: map[string]time.Time{},
	}
	began := time.Now()
	if err := c.loadRobots(ctx, su); err != nil {
		return nil, err
	}

	res := &Result{}
	// Breadth-first, one depth level at a time, so each level's pages can be
	// rendered in one browser session.
	rendering := cfg.Renderer != nil && cfg.Render == RenderAlways
	level := []string{start}
	seen := map[string]bool{start: true}
	for depth := 0; len(level) > 0 && len(res.Pages) < cfg.MaxPages; depth++ {
		var fetched []*Page
		for _, u := range level {
			if len(res.Pages)+len(fetched) >= cfg.MaxPages {
				break
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !c.allowed(u) {
				res.Skipped++
				// Known but unchecked: robots.txt forbids fetching it, so it is never reported.
				c.status[u] = LinkResult{URL: u, Internal: true}
				continue
			}
			page, err := c.fetchPage(ctx, u, depth)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				slog.Debug("crawl fetch", "url", u, "err", err)
			}
			if page != nil {
				fetched = append(fetched, page)
			}
		}
		if depth == 0 && !rendering && cfg.Renderer != nil && (cfg.Render == "" || cfg.Render == RenderAuto) &&
			len(fetched) > 0 && LooksJSRendered(fetched[0].HTML) {
			slog.Info("start page is built by JavaScript; rendering pages in a browser", "url", fetched[0].URL)
			rendering = true
		}
		if rendering {
			if c.render(ctx, fetched) {
				res.Rendered = true
			} else {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				rendering = false // don't retry a renderer that failed; finish with plain HTML
			}
		}
		res.Pages = append(res.Pages, fetched...)
		if depth >= cfg.MaxDepth {
			break
		}
		var next []string
		for _, p := range fetched {
			for _, l := range p.Links {
				if seen[l] || !c.internal(l) {
					continue
				}
				seen[l] = true
				next = append(next, l)
			}
		}
		level = next
	}
	res.RenderError = c.renderErr

	// Inlinks: how many crawled pages link to each page (demand signal).
	in := map[string]int{}
	for _, p := range res.Pages {
		for _, l := range p.Links {
			if l != p.URL {
				in[l]++
			}
		}
	}
	for _, p := range res.Pages {
		p.Inlinks = in[p.URL]
	}

	if !c.cfg.SkipLinks {
		res.LinksChecked = c.checkLinks(ctx, res.Pages)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res.Duration = time.Since(began)
	return res, nil
}

type crawler struct {
	cfg     Config
	host    string
	client  *http.Client
	robots  *robotstxt.Group
	delay   time.Duration
	status  map[string]LinkResult // every URL we know the outcome for
	lastHit map[string]time.Time  // per-host politeness clock

	renderErr string
}

func (c *crawler) loadRobots(ctx context.Context, su *url.URL) error {
	robotsURL := su.Scheme + "://" + su.Host + "/robots.txt"
	res, body, err := c.get(ctx, robotsURL, 512<<10)
	if err != nil {
		return fmt.Errorf("website: robots.txt: %w", err)
	}
	data, err := robotstxt.FromStatusAndBytes(res.StatusCode, body)
	if err != nil {
		return fmt.Errorf("website: robots.txt: %w", err)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("website: robots.txt returned %d; not crawling (site may be down)", res.StatusCode)
	}
	c.robots = data.FindGroup(UserAgent)
	c.delay = time.Duration(float64(time.Second) / c.cfg.RatePerSecond)
	if c.robots != nil && c.robots.CrawlDelay > c.delay {
		c.delay = c.robots.CrawlDelay
	}
	return nil
}

func (c *crawler) allowed(raw string) bool {
	if c.robots == nil {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return c.robots.Test(p)
}

func (c *crawler) internal(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Host == c.host
}

// wait enforces the per-host request interval.
func (c *crawler) wait(ctx context.Context, host string) error {
	interval := c.delay
	if host != c.host {
		interval = time.Second // external hosts: at most 1 request per second each
	}
	if last, ok := c.lastHit[host]; ok {
		if err := sleepCtx(ctx, time.Until(last.Add(interval))); err != nil {
			return err
		}
	}
	c.lastHit[host] = time.Now()
	return nil
}

// get performs one polite GET and reads at most limit bytes of the body.
func (c *crawler) get(ctx context.Context, raw string, limit int64) (*http.Response, []byte, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, nil, err
	}
	if err := c.wait(ctx, u.Host); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, limit))
	return res, body, err
}

// fetchPage fetches url, following up to 5 same-host redirects. It returns
// nil (and records the status) for non-HTML or failed responses.
func (c *crawler) fetchPage(ctx context.Context, raw string, depth int) (*Page, error) {
	current := raw
	began := time.Now()
	for hop := 0; hop <= 5; hop++ {
		res, body, err := c.get(ctx, current, c.cfg.MaxBodyBytes)
		if err != nil {
			c.status[raw] = LinkResult{URL: raw, Internal: true, Error: shortErr(err)}
			return nil, err
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			next, err := normalize(res.Header.Get("Location"), mustParse(current))
			if err != nil || !c.internal(next) || !c.allowed(next) {
				// Redirect off-site (or broken): the link works; we just don't crawl it.
				c.status[raw] = LinkResult{URL: raw, Internal: true, Status: res.StatusCode}
				return nil, nil
			}
			current = next
			continue
		}
		c.status[raw] = LinkResult{URL: raw, Internal: true, Status: res.StatusCode}
		c.status[current] = c.status[raw]
		if res.StatusCode != http.StatusOK || !isHTML(res.Header.Get("Content-Type")) {
			return nil, nil
		}
		base := mustParse(current)
		links, title := extract(body, base)
		return &Page{URL: current, Status: res.StatusCode, Depth: depth, FetchMS: time.Since(began).Milliseconds(),
			HTML: body, Links: links, Title: title}, nil
	}
	c.status[raw] = LinkResult{URL: raw, Internal: true, Error: "too many redirects"}
	return nil, nil
}

// checkLinks fills each page's BadLinks. Crawled URLs are already known;
// others are checked once each (HEAD, falling back to GET), up to MaxLinkChecks.
func (c *crawler) checkLinks(ctx context.Context, pages []*Page) int {
	var todo []string
	want := map[string]bool{}
	for _, p := range pages {
		for _, l := range p.Links {
			if _, known := c.status[l]; known || want[l] {
				continue
			}
			internal := c.internal(l)
			if !internal && !c.cfg.CheckExternal {
				continue
			}
			if internal && !c.allowed(l) {
				continue // robots says no: don't touch it
			}
			want[l] = true
			todo = append(todo, l)
		}
	}
	sort.Strings(todo) // deterministic order; groups requests by host
	if len(todo) > c.cfg.MaxLinkChecks {
		slog.Info("link check cap reached", "found", len(todo), "checking", c.cfg.MaxLinkChecks)
		todo = todo[:c.cfg.MaxLinkChecks]
	}
	for _, l := range todo {
		if ctx.Err() != nil {
			break
		}
		c.status[l] = c.checkOne(ctx, l)
	}

	for _, p := range pages {
		p.BadLinks = nil
		p.Checked = 0
		for _, l := range p.Links {
			r, ok := c.status[l]
			if !ok || (r.Status == 0 && r.Error == "") { // unchecked or robots-skipped
				continue
			}
			p.Checked++
			if r.Bad() {
				p.BadLinks = append(p.BadLinks, r)
			}
		}
	}
	return len(todo)
}

func (c *crawler) checkOne(ctx context.Context, raw string) LinkResult {
	r := LinkResult{URL: raw, Internal: c.internal(raw)}
	u := mustParse(raw)
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		if err := c.wait(ctx, u.Host); err != nil {
			r.Error = shortErr(err)
			return r
		}
		req, err := http.NewRequestWithContext(ctx, method, raw, nil)
		if err != nil {
			r.Error = shortErr(err)
			return r
		}
		req.Header.Set("User-Agent", UserAgent)
		res, err := c.client.Do(req)
		if err != nil {
			r.Error = shortErr(err)
			return r
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		r.Status, r.Error = res.StatusCode, ""
		// Many servers reject HEAD; retry those with GET.
		if method == http.MethodHead && (res.StatusCode == 405 || res.StatusCode == 403 || res.StatusCode == 501) {
			continue
		}
		break
	}
	return r
}

// extract returns the page's links and title.
func extract(body []byte, base *url.URL) ([]string, string) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, ""
	}
	// <base href> changes how relative links resolve.
	var title string
	var hrefs []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "base":
				if h := attr(n, "href"); h != "" {
					if b, err := base.Parse(h); err == nil {
						base = b
					}
				}
			case "title":
				if title == "" && n.FirstChild != nil {
					title = strings.TrimSpace(n.FirstChild.Data)
				}
			case "a", "area":
				// rel=nofollow links are still checked: they must work for visitors.
				hrefs = append(hrefs, attr(n, "href"))
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)

	seen := map[string]bool{}
	var links []string
	for _, h := range hrefs {
		l, err := normalize(h, base)
		if err != nil || seen[l] {
			continue
		}
		seen[l] = true
		links = append(links, l)
	}
	return links, title
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

var errSkip = errors.New("not an http(s) link")

// normalize resolves ref against base and returns a canonical http(s) URL
// without fragment, with lower-case scheme/host and default ports removed.
func normalize(ref string, base *url.URL) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.HasPrefix(ref, "#") {
		return "", errSkip
	}
	u, err := url.Parse(ref)
	if err != nil {
		return "", err
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", errSkip
	}
	if u.Host == "" {
		return "", errSkip
	}
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "http" && strings.HasSuffix(u.Host, ":80")) || (u.Scheme == "https" && strings.HasSuffix(u.Host, ":443")) {
		u.Host = u.Host[:strings.LastIndex(u.Host, ":")]
	}
	u.Fragment, u.RawFragment, u.User = "", "", nil
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String(), nil
}

func mustParse(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil {
		return &url.URL{}
	}
	return u
}

func isHTML(contentType string) bool {
	mt, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mt == "text/html" || mt == "application/xhtml+xml")
}

func shortErr(err error) string {
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return "blocked: private or internal address"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	}
	s := err.Error()
	// Drop the "Get \"url\": " prefix net/http adds.
	if strings.HasPrefix(s, "Get ") || strings.HasPrefix(s, "Head ") {
		if i := strings.LastIndex(s, ": "); i > 0 {
			s = s[i+2:]
		}
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
