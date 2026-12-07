package website

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Render modes for Config.Render.
const (
	RenderAuto   = "auto"   // render when the start page is an empty JavaScript shell
	RenderAlways = "always" // render every page
	RenderNever  = "never"  // plain HTML only
)

// Renderer loads pages in a real browser and returns the DOM after
// JavaScript has run. Pages are rendered one at a time, delay apart.
type Renderer interface {
	Render(ctx context.Context, urls []string, delay time.Duration) ([]Rendered, error)
}

// Rendered is one page from a Renderer.
type Rendered struct {
	URL      string // as requested
	FinalURL string // after redirects and client-side navigation
	Status   int
	HTML     []byte
	Err      string
}

// LooksJSRendered reports whether a page is an app shell: it has scripts but
// almost no visible text, so its content is built in the browser.
func LooksJSRendered(page []byte) bool {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return false
	}
	scripts, text := 0, 0
	var walk func(n *html.Node, inBody bool)
	walk = func(n *html.Node, inBody bool) {
		switch {
		case n.Type == html.TextNode && inBody:
			text += len(strings.Join(strings.Fields(n.Data), ""))
		case n.Type == html.ElementNode:
			switch n.Data {
			case "body":
				inBody = true
			case "script":
				scripts++
				return
			case "style", "noscript", "template":
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch, inBody)
		}
	}
	walk(doc, false)
	return scripts > 0 && text < 50
}

// render replaces each page's HTML and links with the browser's view. A page
// whose render fails, leaves the site or isn't 2xx keeps its plain HTML.
// It returns false if the renderer could not run at all.
func (c *crawler) render(ctx context.Context, pages []*Page) bool {
	if len(pages) == 0 {
		return true
	}
	urls := make([]string, len(pages))
	for i, p := range pages {
		urls[i] = p.URL
	}
	// The renderer spaces its own page loads; space the batch from our requests.
	if err := c.wait(ctx, c.host); err != nil {
		return false
	}
	out, err := c.cfg.Renderer.Render(ctx, urls, c.delay)
	c.lastHit[c.host] = time.Now()
	if err != nil {
		slog.Warn("render failed; using plain HTML", "pages", len(pages), "err", err)
		c.renderErr = err.Error()
		return false
	}
	byURL := make(map[string]Rendered, len(out))
	for _, r := range out {
		byURL[r.URL] = r
	}
	for _, p := range pages {
		r, ok := byURL[p.URL]
		final, ferr := normalize(r.FinalURL, nil)
		switch {
		case !ok:
			continue
		case r.Err != "":
			slog.Debug("render page", "url", p.URL, "err", r.Err)
			continue
		case r.Status < 200 || r.Status > 299, len(r.HTML) == 0, ferr != nil || !c.internal(final):
			continue
		}
		html := r.HTML
		if int64(len(html)) > c.cfg.MaxBodyBytes {
			html = html[:c.cfg.MaxBodyBytes]
		}
		p.HTML = html
		p.Links, p.Title = extract(html, mustParse(final))
		p.Rendered = true
	}
	return true
}
