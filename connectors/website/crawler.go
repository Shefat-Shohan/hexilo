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
	SkipSitemap   bool    // don't read sitemaps (a re-check of one page)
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
	FetchMS  int64 // time spent on the request(s), redirects included, not the politeness wait
	TTFBMS   int64 // time to the first byte of the final answer
	HTML     []byte
	Links    []string // absolute, normalized, deduplicated http(s) links found on the page
	Inlinks  int      // pages in this crawl that link here
	Title    string
	BadLinks []LinkResult
	Checked  int  // links on this page with a known status
	Rendered bool // HTML and links come from a browser, after JavaScript ran

	Description string   // first meta description
	Canonical   string   // absolute rel=canonical URL, if any
	ImageURLs   []string // absolute <img src> URLs, deduplicated
	Assets      []string // absolute stylesheet and script URLs
	RobotsTag   string   // the X-Robots-Tag response header, if any

	// Filled by checkLinks.
	RedirectedLinks []LinkResult // links that answer through one or more redirects
	Images          []LinkResult // checked images, with size when the server says
	CanonicalCheck  *LinkResult  // the canonical URL, when it is another URL

	// Filled after the crawl: other crawled pages with the same title or
	// meta description (empty when unique).
	SameTitle       []string
	SameDescription []string

	// Filled after the crawl (content.go): words of main text, and other
	// pages whose main text is nearly the same.
	WordCount      int
	NearDuplicates []NearDuplicate
}

// LinkResult is the outcome of checking one URL.
type LinkResult struct {
	URL       string   `json:"url"`
	Status    int      `json:"status,omitempty"` // final status, after redirects
	Error     string   `json:"error,omitempty"`
	Internal  bool     `json:"internal"`
	Redirects []string `json:"redirects,omitempty"` // URLs it was redirected through, in order, ending at the final URL
	Bytes     int64    `json:"bytes,omitempty"`     // Content-Length of the final answer, when given
	Type      string   `json:"type,omitempty"`      // Content-Type of the final answer
}

// Bad reports whether the link is broken or unreachable.
func (l LinkResult) Bad() bool { return l.Error != "" || l.Status >= 400 }

// Result is a finished crawl.
type Result struct {
	Pages        []*Page
	Skipped      int // URLs disallowed by robots.txt
	LinksChecked int
	Duration     time.Duration
	Rendered     bool     // pages were rendered in a browser
	RenderError  string   // why rendering failed, if it did
	Sitemap      *Sitemap // nil when sitemaps were not read (SkipSitemap)
	Robots       *Robots  // robots.txt as read
	TLS          *TLSInfo // the certificate of an HTTPS site, or why it was refused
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
	if !cfg.SkipSitemap {
		res.Sitemap = c.readSitemaps(ctx, c.sitemaps, su.Scheme+"://"+su.Host)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	// Breadth-first, one depth level at a time, so each level's pages can be
	// rendered in one browser session.
	rendering := cfg.Renderer != nil && cfg.Render == RenderAlways
	level := []string{start}
	seen := map[string]bool{start: true}
	got := map[string]bool{} // final URLs of pages fetched (a redirect can lead to a page already fetched)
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
			if page != nil && !got[page.URL] {
				got[page.URL] = true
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
		// Pages only the sitemap knows about (no link reaches them) are
		// crawled as if the start page linked to them, after the linked ones.
		if depth == 0 && res.Sitemap != nil {
			for _, l := range res.Sitemap.URLs {
				if !seen[l] {
					seen[l] = true
					next = append(next, l)
				}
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
	markDuplicates(res.Pages)
	markContent(res.Pages)
	c.robotsInfo.checkAssets(res.Pages, c.host)
	res.Robots, res.TLS = c.robotsInfo, c.tls

	if !c.cfg.SkipLinks {
		res.LinksChecked = c.checkLinks(ctx, res.Pages)
	}
	if res.Sitemap != nil && res.Sitemap.Found {
		c.checkSitemap(ctx, res.Sitemap)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	res.Duration = time.Since(began)
	return res, nil
}

type crawler struct {
	cfg        Config
	host       string
	client     *http.Client
	robots     *robotstxt.Group
	delay      time.Duration
	sitemaps   []string // Sitemap: lines from robots.txt
	robotsInfo *Robots
	tls        *TLSInfo
	lastTTFB   time.Duration // of the last get
	lastTook   time.Duration
	status     map[string]LinkResult // every URL we know the outcome for
	lastHit    map[string]time.Time  // per-host politeness clock

	renderErr string
}

func (c *crawler) loadRobots(ctx context.Context, su *url.URL) error {
	robotsURL := su.Scheme + "://" + su.Host + "/robots.txt"
	res, body, err := c.get(ctx, robotsURL, 512<<10)
	if err != nil {
		if c.tls != nil && c.tls.Error != "" {
			return fmt.Errorf("%w: %s", ErrBadCertificate, c.tls.Error)
		}
		return fmt.Errorf("website: robots.txt: %w", err)
	}
	data, err := robotstxt.FromStatusAndBytes(res.StatusCode, body)
	if err != nil && res.StatusCode == http.StatusOK {
		// Rules before any User-agent line make the parser give up; crawlers
		// (Google included) ignore those lines and read the rest.
		data, err = robotstxt.FromStatusAndBytes(res.StatusCode, withoutOrphanRules(body))
	}
	if err != nil {
		return fmt.Errorf("website: robots.txt: %w", err)
	}
	if res.StatusCode >= 500 {
		return fmt.Errorf("website: robots.txt returned %d; not crawling (site may be down)", res.StatusCode)
	}
	c.robots = data.FindGroup(UserAgent)
	c.sitemaps = data.Sitemaps
	c.robotsInfo = newRobots(robotsURL, res.StatusCode, body, data)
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
	start := time.Now()
	res, err := c.client.Do(req)
	if err != nil {
		c.noteTLSError(u, err)
		return nil, nil, err
	}
	c.lastTTFB = time.Since(start)
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, limit))
	c.lastTook = time.Since(start)
	c.noteTLS(u, res)
	return res, body, err
}

// fetchPage fetches url, following up to 5 same-host redirects. It returns
// nil (and records the status) for non-HTML or failed responses.
func (c *crawler) fetchPage(ctx context.Context, raw string, depth int) (*Page, error) {
	current := raw
	var took time.Duration // request time only: the politeness wait is not the site's fault
	var hops []string
	for hop := 0; hop <= 5; hop++ {
		res, body, err := c.get(ctx, current, c.cfg.MaxBodyBytes)
		took += c.lastTook
		if err != nil {
			c.status[raw] = LinkResult{URL: raw, Internal: true, Error: shortErr(err), Redirects: hops}
			return nil, err
		}
		if res.StatusCode >= 300 && res.StatusCode < 400 {
			next, err := normalize(res.Header.Get("Location"), mustParse(current))
			if err != nil || !c.internal(next) || !c.allowed(next) {
				// Redirect off-site (or broken): the link works; we just don't crawl it.
				c.status[raw] = LinkResult{URL: raw, Internal: true, Status: res.StatusCode, Redirects: hops}
				return nil, nil
			}
			current = next
			hops = append(hops, next)
			continue
		}
		c.status[raw] = LinkResult{URL: raw, Internal: true, Status: res.StatusCode, Redirects: hops,
			Bytes: res.ContentLength, Type: res.Header.Get("Content-Type")}
		if current != raw {
			r := c.status[raw]
			r.URL, r.Redirects = current, nil
			c.status[current] = r
		}
		if res.StatusCode != http.StatusOK || !isHTML(res.Header.Get("Content-Type")) {
			return nil, nil
		}
		p := &Page{URL: current, Status: res.StatusCode, Depth: depth, FetchMS: took.Milliseconds(),
			TTFBMS: c.lastTTFB.Milliseconds(), HTML: body, RobotsTag: strings.Join(res.Header.Values("X-Robots-Tag"), ", ")}
		p.apply(extract(body, mustParse(current)))
		return p, nil
	}
	c.status[raw] = LinkResult{URL: raw, Internal: true, Error: "too many redirects", Redirects: hops}
	return nil, nil
}

// checkLinks checks what the pages point at: links, images and canonical
// URLs. Crawled URLs are already known; others are checked once each (HEAD,
// falling back to GET, following redirects), up to MaxLinkChecks.
func (c *crawler) checkLinks(ctx context.Context, pages []*Page) int {
	var todo []string
	want := map[string]bool{}
	add := func(l string) {
		if _, known := c.status[l]; known || want[l] {
			return
		}
		internal := c.internal(l)
		if !internal && !c.cfg.CheckExternal {
			return
		}
		if internal && !c.allowed(l) {
			return // robots says no: don't touch it
		}
		want[l] = true
		todo = append(todo, l)
	}
	for _, p := range pages {
		for _, l := range p.Links {
			add(l)
		}
		for _, l := range p.ImageURLs {
			add(l)
		}
		if p.Canonical != "" && p.Canonical != p.URL {
			add(p.Canonical)
		}
	}
	sort.Strings(todo) // deterministic order; groups requests by host
	if len(todo) > c.cfg.MaxLinkChecks {
		slog.Info("link check cap reached", "found", len(todo), "checking", c.cfg.MaxLinkChecks)
		todo = todo[:c.cfg.MaxLinkChecks]
	}
	images := map[string]bool{}
	for _, p := range pages {
		for _, l := range p.ImageURLs {
			images[l] = true
		}
	}
	for _, l := range todo {
		if ctx.Err() != nil {
			break
		}
		r := c.checkOne(ctx, l)
		if images[l] && r.Status == http.StatusOK && r.Bytes <= 0 {
			// The server did not say how big the image is: count it.
			r.Bytes = c.measure(ctx, r.URL, r.Redirects)
		}
		c.status[l] = r
	}

	known := func(l string) (LinkResult, bool) {
		r, ok := c.status[l]
		return r, ok && (r.Status != 0 || r.Error != "") // false: unchecked or robots-skipped
	}
	for _, p := range pages {
		p.BadLinks, p.RedirectedLinks, p.Images, p.CanonicalCheck = nil, nil, nil, nil
		p.Checked = 0
		for _, l := range p.Links {
			r, ok := known(l)
			if !ok {
				continue
			}
			p.Checked++
			if r.Bad() {
				p.BadLinks = append(p.BadLinks, r)
			}
			if len(r.Redirects) > 0 {
				p.RedirectedLinks = append(p.RedirectedLinks, r)
			}
		}
		for _, l := range p.ImageURLs {
			if r, ok := known(l); ok {
				p.Images = append(p.Images, r)
			}
		}
		if p.Canonical != "" && p.Canonical != p.URL {
			if r, ok := known(p.Canonical); ok {
				p.CanonicalCheck = &r
			}
		}
	}
	return len(todo)
}

// checkOne checks a URL, following up to 5 redirects so the final answer
// counts (a link that redirects to a 404 is broken) and the hops are known.
func (c *crawler) checkOne(ctx context.Context, raw string) LinkResult {
	r := LinkResult{URL: raw, Internal: c.internal(raw)}
	current := raw
	for hop := 0; hop <= 5; hop++ {
		res, err := c.probe(ctx, current)
		if err != nil {
			r.Error = shortErr(err)
			return r
		}
		r.Status, r.Error = res.StatusCode, ""
		r.Bytes, r.Type = res.ContentLength, res.Header.Get("Content-Type")
		if res.StatusCode < 300 || res.StatusCode >= 400 || res.Header.Get("Location") == "" {
			return r
		}
		next, err := normalize(res.Header.Get("Location"), mustParse(current))
		if err != nil || (c.internal(next) && !c.allowed(next)) {
			return r // the redirect itself answered; don't follow it where we may not go
		}
		current = next
		r.Redirects = append(r.Redirects, next)
	}
	r.Error = "too many redirects"
	return r
}

// measure downloads a file to count its bytes (up to maxMeasureBytes), for
// servers that send no Content-Length. It returns 0 when that fails.
func (c *crawler) measure(ctx context.Context, raw string, redirects []string) int64 {
	if len(redirects) > 0 {
		raw = redirects[len(redirects)-1]
	}
	res, body, err := c.get(ctx, raw, maxMeasureBytes)
	if err != nil || res.StatusCode != http.StatusOK {
		return 0
	}
	return int64(len(body))
}

// maxMeasureBytes caps measure: anything this big is reported as at least this big.
const maxMeasureBytes = 5 << 20

// probe requests raw once (HEAD, or GET when the server refuses HEAD).
func (c *crawler) probe(ctx context.Context, raw string) (*http.Response, error) {
	u := mustParse(raw)
	var res *http.Response
	for _, method := range []string{http.MethodHead, http.MethodGet} {
		if err := c.wait(ctx, u.Host); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, method, raw, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", UserAgent)
		res, err = c.client.Do(req)
		if err != nil {
			return nil, err
		}
		io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
		res.Body.Close()
		// Many servers reject HEAD; retry those with GET.
		if method == http.MethodHead && (res.StatusCode == 405 || res.StatusCode == 403 || res.StatusCode == 501) {
			continue
		}
		break
	}
	return res, nil
}

// parsed is what extract finds in a page.
type parsed struct {
	links, images      []string
	assets             []string
	title, description string
	canonical          string
}

// apply sets the page fields extract found.
func (p *Page) apply(x parsed) {
	p.Links, p.ImageURLs, p.Title, p.Description, p.Canonical = x.links, x.images, x.title, x.description, x.canonical
	p.Assets = x.assets
}

// extract returns the page's links, images, title, meta description and
// canonical URL.
func extract(body []byte, base *url.URL) parsed {
	var x parsed
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return x
	}
	// <base href> changes how relative links resolve.
	var hrefs, srcs, assets []string
	var canonical string
	descSeen := false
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
				if x.title == "" && n.FirstChild != nil {
					x.title = strings.TrimSpace(n.FirstChild.Data)
				}
			case "meta":
				if strings.EqualFold(attr(n, "name"), "description") && !descSeen {
					descSeen = true
					x.description = attr(n, "content")
				}
			case "link":
				if canonical == "" && hasToken(attr(n, "rel"), "canonical") {
					canonical = attr(n, "href")
				}
				if hasToken(attr(n, "rel"), "stylesheet") && attr(n, "href") != "" {
					assets = append(assets, attr(n, "href"))
				}
			case "script":
				if s := attr(n, "src"); s != "" {
					assets = append(assets, s)
				}
			case "img":
				// data: URIs are inline; there is nothing to fetch.
				if s := attr(n, "src"); s != "" && !strings.HasPrefix(strings.ToLower(s), "data:") {
					srcs = append(srcs, s)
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

	x.links = normalizeAll(hrefs, base)
	x.images = normalizeAll(srcs, base)
	x.assets = normalizeAll(assets, base)
	if canonical != "" {
		x.canonical, _ = normalize(canonical, base)
	}
	return x
}

func normalizeAll(refs []string, base *url.URL) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range refs {
		l, err := normalize(h, base)
		if err != nil || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}

func hasToken(list, token string) bool {
	for _, t := range strings.Fields(list) {
		if strings.EqualFold(t, token) {
			return true
		}
	}
	return false
}

// markDuplicates fills SameTitle and SameDescription: the other crawled
// pages that share a page's (non-empty) title or meta description.
func markDuplicates(pages []*Page) {
	group := func(key func(*Page) string, set func(*Page, []string)) {
		by := map[string][]*Page{}
		for _, p := range pages {
			if k := strings.ToLower(strings.Join(strings.Fields(key(p)), " ")); k != "" {
				by[k] = append(by[k], p)
			}
		}
		for _, ps := range by {
			if len(ps) < 2 {
				continue
			}
			for _, p := range ps {
				var others []string
				for _, o := range ps {
					if o != p {
						others = append(others, o.URL)
					}
				}
				set(p, others)
			}
		}
	}
	group(func(p *Page) string { return p.Title }, func(p *Page, o []string) { p.SameTitle = o })
	group(func(p *Page) string { return p.Description }, func(p *Page, o []string) { p.SameDescription = o })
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
