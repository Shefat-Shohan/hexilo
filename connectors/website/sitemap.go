package website

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
)

// Sitemap is what the crawl learned from the site's XML sitemaps.
//
// The sitemaps named in robots.txt are read; when there are none, the
// crawler tries /sitemap.xml. Sitemap index files are followed. Only
// sitemaps on the crawled host are fetched (another host is not ours to
// load), and at most maxSitemapFiles files and maxSitemapURLs page URLs are
// read.
type Sitemap struct {
	URL    string // the first sitemap tried (the cell key)
	Found  bool   // at least one sitemap file was read
	Status int    // HTTP status of URL
	Error  string // why URL could not be read
	Body   []byte // the body of URL, for the sitemap cell

	Files     []string // sitemap files read, index files included
	Failed    []LinkResult
	Skipped   []string // sitemaps on another host, or past the file cap
	URLs      []string // page URLs listed on the crawled host, normalized, in order
	OtherHost int      // page URLs listed on another host (not crawled)
	Truncated bool     // more than maxSitemapURLs were listed

	// Filled after the crawl: what each listed URL answered, for the ones
	// that do not answer 200 directly (broken, redirected, blocked by
	// robots.txt) or could not be checked within the cap.
	Problems  []LinkResult
	Blocked   []string // listed, but robots.txt disallows them
	Unchecked int
}

const (
	maxSitemapFiles = 10
	maxSitemapURLs  = 5000
	maxSitemapBytes = 10 << 20 // the protocol's own limit is 50 MB uncompressed
	maxSitemapCheck = 200      // listed URLs the crawl did not reach that are checked
)

// readSitemaps loads the site's sitemaps. robots are the Sitemap: lines from
// robots.txt; base is the start URL.
func (c *crawler) readSitemaps(ctx context.Context, robots []string, base string) *Sitemap {
	sm := &Sitemap{}
	queue := robots
	if len(queue) == 0 {
		queue = []string{base + "/sitemap.xml"}
	}
	seenFile := map[string]bool{}
	seenURL := map[string]bool{}
	for len(queue) > 0 {
		raw := queue[0]
		queue = queue[1:]
		u, err := normalize(raw, mustParse(base))
		if err != nil || seenFile[u] {
			continue
		}
		seenFile[u] = true
		if sm.URL == "" {
			sm.URL = u
		}
		if !c.internal(u) || len(sm.Files) >= maxSitemapFiles {
			sm.Skipped = append(sm.Skipped, u)
			continue
		}
		if !c.allowed(u) {
			sm.Failed = append(sm.Failed, LinkResult{URL: u, Internal: true, Error: "robots.txt disallows it"})
			continue
		}
		res, body, err := c.get(ctx, u, maxSitemapBytes)
		r := LinkResult{URL: u, Internal: true}
		if err != nil {
			if ctx.Err() != nil {
				return sm
			}
			r.Error = shortErr(err)
		} else {
			r.Status = res.StatusCode
		}
		if u == sm.URL {
			sm.Status, sm.Error = r.Status, r.Error
		}
		if r.Error != "" || r.Status != 200 {
			sm.Failed = append(sm.Failed, r)
			continue
		}
		if strings.HasSuffix(strings.ToLower(u), ".gz") || bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
			if body, err = gunzip(body); err != nil {
				sm.Failed = append(sm.Failed, LinkResult{URL: u, Internal: true, Status: r.Status, Error: "not a valid gzip file"})
				continue
			}
		}
		kind, locs, err := parseSitemap(body)
		if err != nil {
			sm.Failed = append(sm.Failed, LinkResult{URL: u, Internal: true, Status: r.Status, Error: "not a valid sitemap: " + err.Error()})
			continue
		}
		sm.Found = true
		sm.Files = append(sm.Files, u)
		if u == sm.URL {
			sm.Body = body
		}
		if kind == "sitemapindex" {
			queue = append(queue, locs...)
			continue
		}
		for _, loc := range locs {
			p, err := normalize(loc, mustParse(u))
			if err != nil || seenURL[p] {
				continue
			}
			seenURL[p] = true
			if !c.internal(p) {
				sm.OtherHost++
				continue
			}
			if len(sm.URLs) >= maxSitemapURLs {
				sm.Truncated = true
				continue
			}
			sm.URLs = append(sm.URLs, p)
		}
	}
	if sm.URL != "" && sm.Body == nil && sm.Found {
		// The first sitemap failed but another worked: show the one that worked.
		sm.URL = sm.Files[0]
		sm.Status, sm.Error = 200, ""
	}
	slog.Debug("sitemaps read", "files", len(sm.Files), "urls", len(sm.URLs), "failed", len(sm.Failed))
	return sm
}

// checkSitemap records what each listed URL answered. URLs the crawl
// fetched are already known; up to maxSitemapCheck others are checked.
func (c *crawler) checkSitemap(ctx context.Context, sm *Sitemap) {
	checked := 0
	for _, u := range sm.URLs {
		if !c.allowed(u) {
			sm.Blocked = append(sm.Blocked, u)
			continue
		}
		r, known := c.status[u]
		if !known {
			if checked >= maxSitemapCheck || c.cfg.SkipLinks {
				sm.Unchecked++
				continue
			}
			checked++
			r = c.checkOne(ctx, u)
			c.status[u] = r
			if ctx.Err() != nil {
				return
			}
		}
		if r.Bad() || len(r.Redirects) > 0 || (r.Status >= 300 && r.Status < 400) {
			sm.Problems = append(sm.Problems, r)
		}
	}
}

// parseSitemap returns the root element (urlset or sitemapindex) and its
// <loc> values.
func parseSitemap(body []byte) (string, []string, error) {
	var doc struct {
		XMLName xml.Name
		URLs    []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
		Sitemaps []struct {
			Loc string `xml:"loc"`
		} `xml:"sitemap"`
	}
	if err := xml.Unmarshal(body, &doc); err != nil {
		return "", nil, err
	}
	var locs []string
	switch doc.XMLName.Local {
	case "urlset":
		for _, u := range doc.URLs {
			if l := strings.TrimSpace(u.Loc); l != "" {
				locs = append(locs, l)
			}
		}
	case "sitemapindex":
		for _, s := range doc.Sitemaps {
			if l := strings.TrimSpace(s.Loc); l != "" {
				locs = append(locs, l)
			}
		}
	default:
		return "", nil, fmt.Errorf("root element is <%s>, not <urlset> or <sitemapindex>", doc.XMLName.Local)
	}
	return doc.XMLName.Local, locs, nil
}

func gunzip(b []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, maxSitemapBytes))
}

// ReadSitemap reads the site's sitemaps and checks the URLs they list,
// without crawling pages: a re-check after the sitemap was fixed. It obeys
// robots.txt and the rate limit like Crawl. cfg.StartURL may be any URL on
// the site.
func ReadSitemap(ctx context.Context, cfg Config) (*Sitemap, error) {
	cfg.defaults()
	start, err := normalize(cfg.StartURL, nil)
	if err != nil {
		return nil, fmt.Errorf("website: start url: %w", err)
	}
	su := mustParse(start)
	c := &crawler{
		cfg:     cfg,
		host:    su.Host,
		client:  newHTTPClient(cfg.Timeout, cfg.AllowPrivate),
		status:  map[string]LinkResult{},
		lastHit: map[string]time.Time{},
	}
	if err := c.loadRobots(ctx, su); err != nil {
		return nil, err
	}
	sm := c.readSitemaps(ctx, c.sitemaps, su.Scheme+"://"+su.Host)
	if sm.Found {
		c.cfg.SkipLinks = false
		c.checkSitemap(ctx, sm)
	}
	return sm, ctx.Err()
}
