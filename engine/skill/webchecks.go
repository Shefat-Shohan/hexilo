package skill

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// Page rule skills added for plan v0.6 Phase 1 (headings, images, HTTP
// status). Like seo-tags and broken-links they read the crawled HTML or what
// the crawler stored in the cell context, and need no network.
func pageBuiltins() []*Skill {
	return []*Skill{
		{
			Name:        "headings",
			Description: "Heading structure: skipped heading levels and empty headings",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     10 * time.Second,
			fn:          headingsCheck,
		},
		{
			Name:        "images",
			Description: "Images that fail to load or are too heavy for the web",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     5 * time.Second,
			fn:          imagesCheck,
		},
		{
			Name:        "redirect-chains",
			Description: "Internal links that reach their page through two or more redirects",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     5 * time.Second,
			fn:          redirectChains,
		},
	}
}

// ---------- headings ----------

type heading struct {
	level int
	text  string // visible text, or the alt/aria-label that names it
}

// readHeadings returns the body's headings in document order.
func readHeadings(content []byte) ([]heading, error) {
	doc, err := html.Parse(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	var out []heading
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch t := strings.ToLower(n.Data); t {
			case "script", "style", "noscript", "template", "svg":
				return
			case "h1", "h2", "h3", "h4", "h5", "h6":
				out = append(out, heading{level: int(t[1] - '0'), text: accessibleName(n)})
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return out, nil
}

// accessibleName is a heading's text, or failing that what names it for a
// screen reader (aria-label, or the alt text of an image inside it).
func accessibleName(n *html.Node) string {
	if s := strings.TrimSpace(text(n)); s != "" {
		return s
	}
	if s := strings.TrimSpace(getAttr(n, "aria-label")); s != "" {
		return s
	}
	var alt string
	var walk func(*html.Node)
	walk = func(c *html.Node) {
		if alt != "" {
			return
		}
		if c.Type == html.ElementNode && strings.EqualFold(c.Data, "img") {
			alt = strings.TrimSpace(getAttr(c, "alt"))
		}
		for ch := c.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return alt
}

func headingsCheck(_ context.Context, cell Cell, content []byte) ([]Finding, error) {
	if status, ok := cell.Context["status"].(float64); ok && status != 200 {
		return nil, nil
	}
	if h, err := readHead(content); err != nil {
		return nil, err
	} else if h.jsRendered() {
		return nil, nil // the headings are built in the browser; this HTML has none to judge
	}
	hs, err := readHeadings(content)
	if err != nil {
		return nil, err
	}
	var out []Finding

	// A level may go down by any amount (h4 back to h2) but up by one only.
	var jumps []string
	for i := 1; i < len(hs); i++ {
		if prev, cur := hs[i-1], hs[i]; cur.level > prev.level+1 {
			jumps = append(jumps, fmt.Sprintf("h%d %q is followed by h%d %q", prev.level, clipText(prev.text), cur.level, clipText(cur.text)))
		}
	}
	if len(jumps) > 0 {
		out = append(out, Finding{Severity: "low",
			Title:        fmt.Sprintf("Heading levels are skipped (%d place(s))", len(jumps)),
			Evidence:     jumps,
			SuggestedFix: "Go down one level at a time (h1, then h2, then h3) so screen readers and search engines see the page's outline",
			Confidence:   0.85})
	}

	var empty []string
	for i, h := range hs {
		if h.text == "" {
			empty = append(empty, fmt.Sprintf("heading %d of %d is an empty <h%d>", i+1, len(hs), h.level))
		}
	}
	if len(empty) > 0 {
		out = append(out, Finding{Severity: "low",
			Title:        fmt.Sprintf("%d empty heading(s)", len(empty)),
			Evidence:     empty,
			SuggestedFix: "Give the heading text, or remove it if it is only there for spacing",
			Confidence:   0.9})
	}
	return out, nil
}

func clipText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

// ---------- images ----------

// Images heavier than this slow a page down on mobile; well-compressed web
// photos are usually far below it.
const (
	imageLargeBytes = 500 << 10
	imageHugeBytes  = 1 << 20
)

func imagesCheck(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	raw, _ := cell.Context["images"].([]any)
	var broken, large []string
	maxBytes := 0.0
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		u, status, errText := str(m["url"]), num(m["status"]), str(m["error"])
		switch {
		case errText != "":
			broken = append(broken, fmt.Sprintf("%s → %s", u, errText))
		case status >= 400:
			broken = append(broken, fmt.Sprintf("%s → HTTP %d", u, int(status)))
		case num(m["bytes"]) >= imageLargeBytes:
			b := num(m["bytes"])
			maxBytes = max(maxBytes, b)
			large = append(large, fmt.Sprintf("%s: %s (%s)", u, humanBytes(b), str(m["type"])))
		}
	}
	var out []Finding
	if len(broken) > 0 {
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("%d image(s) on this page fail to load", len(broken)),
			Evidence:     broken,
			SuggestedFix: "Fix the image address, upload the missing file, or remove the <img>",
			Confidence:   0.95})
	}
	if len(large) > 0 {
		sev := "low"
		if maxBytes >= imageHugeBytes {
			sev = "medium"
		}
		out = append(out, Finding{Severity: sev,
			Title:        fmt.Sprintf("%d image(s) over %s", len(large), humanBytes(imageLargeBytes)),
			Evidence:     large,
			SuggestedFix: "Resize the image to the largest size it is shown at and save it as WebP or a compressed JPEG",
			Confidence:   0.9})
	}
	return out, nil
}

func humanBytes(b float64) string {
	if b >= 1<<20 {
		return fmt.Sprintf("%.1f MB", b/(1<<20))
	}
	return fmt.Sprintf("%.0f KB", b/(1<<10))
}

func num(v any) float64 {
	f, _ := v.(float64)
	return f
}

// ---------- HTTP status: redirect chains ----------

// redirectChains reports internal links that need two or more redirects to
// reach their page: each hop costs the visitor a round trip and search
// engines may stop following. A single redirect is normal (e.g. /blog to
// /blog/) and not reported.
func redirectChains(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	raw, _ := cell.Context["redirected_links"].([]any)
	var chains []string
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		hops, _ := m["redirects"].([]any)
		if internal, _ := m["internal"].(bool); !internal || len(hops) < 2 {
			continue
		}
		path := []string{str(m["url"])}
		for _, h := range hops {
			path = append(path, str(h))
		}
		chains = append(chains, fmt.Sprintf("%s (%d redirects)", strings.Join(path, " → "), len(hops)))
	}
	if len(chains) == 0 {
		return nil, nil
	}
	return []Finding{{Severity: "low",
		Title:        fmt.Sprintf("%d link(s) on this page go through 2 or more redirects", len(chains)),
		Evidence:     chains,
		SuggestedFix: "Point the link straight at the final address, and make old addresses redirect there in one step",
		Confidence:   0.9}}, nil
}

// ---------- seo-tags additions: duplicates, canonical, intended noindex ----------

// siteFindings are seo-tags findings that need the crawler's view of the
// whole site: duplicate titles and descriptions, and a broken canonical URL.
func siteFindings(cell Cell, h *headInfo) []Finding {
	var out []Finding
	same := func(key, current, what, fix string) {
		m, _ := cell.Context[key].(map[string]any)
		pages, _ := m["pages"].([]any)
		// Compared with the page as it is now, so a re-check after a fix
		// (a new title) no longer reports it.
		if len(pages) == 0 || current == "" || !sameText(current, str(m["text"])) {
			return
		}
		ev := []string{quote(current)}
		for _, p := range pages {
			ev = append(ev, "also on "+str(p))
		}
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("%s is the same on %d other page(s)", what, len(pages)),
			Evidence:     ev,
			SuggestedFix: fix,
			Confidence:   0.9})
	}
	same("same_title", first(h.titles), "Title",
		"Give every page its own title that says what is on that page")
	same("same_description", first(h.descriptions), "Meta description",
		"Write a meta description for each page that summarises that page")

	if c, ok := cell.Context["canonical_check"].(map[string]any); ok {
		status, errText := num(c["status"]), str(c["error"])
		if errText != "" || status >= 400 {
			why := errText
			if why == "" {
				why = fmt.Sprintf("HTTP %d", int(status))
			}
			out = append(out, Finding{Severity: "high",
				Title:        fmt.Sprintf("Canonical URL is broken (%s)", why),
				Evidence:     []string{fmt.Sprintf("<link rel=\"canonical\" href=\"%s\"> → %s", str(c["url"]), why)},
				SuggestedFix: "Point the canonical link at this page's own address (or the live page it duplicates); search engines may drop a page whose canonical is broken",
				Confidence:   0.95})
		}
	}
	return out
}

func sameText(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	return norm(a) == norm(b)
}

// noindexIntended matches pages that are normally kept out of search on
// purpose: carts, checkouts, accounts, log-in and search results, thank-you
// pages. noindex there is correct, not a problem.
var noindexIntended = regexp.MustCompile(`(?i)/(cart|basket|bag|checkout|account|my-account|login|log-in|signin|sign-in|register|signup|sign-up|search|thank-?you|thanks|order-(confirmation|received))(/|\.|$)`)

func noindexOK(cell Cell) bool {
	u, err := url.Parse(str(cell.Context["url"]))
	return err == nil && noindexIntended.MatchString(u.Path)
}
