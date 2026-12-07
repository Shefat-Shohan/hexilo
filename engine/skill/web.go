package skill

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// Website rule skills. They read the crawled HTML (seo-tags) or the link
// results the crawler stored in the cell context (broken-links), so they
// need no network themselves.
func webBuiltins() []*Skill {
	return []*Skill{
		{
			Name:        "seo-tags",
			Description: "Missing, weak or duplicate title and meta description, h1, viewport, broken canonical; noindex",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     10 * time.Second,
			fn:          seoTags,
		},
		{
			Name:        "broken-links",
			Description: "Links on the page that return an error or cannot be reached",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     5 * time.Second,
			fn:          brokenLinks,
		},
	}
}

type headInfo struct {
	titles       []string
	descriptions []string
	h1           []string
	viewport     bool
	robots       []string // "robots: noindex", "googlebot: noindex"
	scripts      int
	bodyText     int // visible characters in <body>, spaces excluded
}

func readHead(content []byte) (*headInfo, error) {
	doc, err := html.Parse(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	h := &headInfo{}
	var walk func(n *html.Node, inSVG, inBody bool)
	walk = func(n *html.Node, inSVG, inBody bool) {
		if n.Type == html.TextNode && inBody {
			h.bodyText += len(strings.Join(strings.Fields(n.Data), ""))
		}
		if n.Type == html.ElementNode {
			switch strings.ToLower(n.Data) {
			case "body":
				inBody = true
			case "script":
				h.scripts++
				return // code, not visible text
			case "style", "noscript", "template":
				return
			case "svg":
				inSVG = true // <title> inside inline SVG is not the page title
			case "title":
				if !inSVG {
					h.titles = append(h.titles, text(n))
				}
			case "meta":
				name := strings.ToLower(getAttr(n, "name"))
				switch name {
				case "description":
					h.descriptions = append(h.descriptions, strings.TrimSpace(getAttr(n, "content")))
				case "viewport":
					h.viewport = strings.TrimSpace(getAttr(n, "content")) != ""
				case "robots", "googlebot":
					// googlebot rules apply to Google only, which is most search traffic.
					if c := strings.ToLower(getAttr(n, "content")); c != "" {
						h.robots = append(h.robots, name+": "+c)
					}
				}
			case "h1":
				h.h1 = append(h.h1, text(n))
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch, inSVG, inBody)
		}
	}
	walk(doc, false, false)
	return h, nil
}

// Thresholds follow common search-result display limits.
const (
	titleMax = 60
	titleMin = 10
	descMax  = 160
	descMin  = 50
)

func seoTags(_ context.Context, cell Cell, content []byte) ([]Finding, error) {
	if status, ok := cell.Context["status"].(float64); ok && status != 200 {
		return nil, nil // only judge pages that loaded
	}
	h, err := readHead(content)
	if err != nil {
		return nil, err
	}
	var out []Finding
	add := func(sev, title, fix string, conf float64, evidence ...string) {
		if evidence == nil {
			evidence = []string{}
		}
		out = append(out, Finding{Severity: sev, Title: title, SuggestedFix: fix, Confidence: conf, Evidence: evidence})
	}

	switch title := first(h.titles); {
	case len(h.titles) == 0 || title == "":
		add("high", "Page has no title", "Add a unique <title> of 10-60 characters describing the page", 0.98)
	case utf8.RuneCountInString(title) > titleMax:
		add("low", fmt.Sprintf("Title is too long (%d characters)", utf8.RuneCountInString(title)),
			fmt.Sprintf("Shorten the title to %d characters or fewer so search results do not cut it off", titleMax), 0.75, quote(title))
	case utf8.RuneCountInString(title) < titleMin:
		add("low", fmt.Sprintf("Title is very short (%d characters)", utf8.RuneCountInString(title)),
			"Use a more descriptive title", 0.6, quote(title))
	}
	if len(h.titles) > 1 {
		add("low", fmt.Sprintf("Page has %d title tags", len(h.titles)), "Keep exactly one <title>", 0.85, quoteAll(h.titles)...)
	}

	switch desc := first(h.descriptions); {
	case len(h.descriptions) == 0:
		add("medium", "Page has no meta description", "Add a meta description of 50-160 characters summarising the page", 0.95)
	case desc == "":
		add("medium", "Page has an empty meta description", "Fill in the meta description with 50-160 characters summarising the page", 0.95,
			`<meta name="description" content="">`)
	case utf8.RuneCountInString(desc) > descMax:
		add("low", fmt.Sprintf("Meta description is too long (%d characters)", utf8.RuneCountInString(desc)),
			fmt.Sprintf("Shorten it to %d characters or fewer", descMax), 0.6, quote(desc))
	case utf8.RuneCountInString(desc) < descMin:
		add("low", fmt.Sprintf("Meta description is very short (%d characters)", utf8.RuneCountInString(desc)),
			"Describe the page in 50-160 characters", 0.6, quote(desc))
	}

	// A page whose body is empty but has scripts is built in the browser
	// (React, Vue, ...). Its headings don't exist in this HTML, so they are
	// not judged; head tags are, since crawlers and link previews that don't
	// run JavaScript see exactly this.
	if h.jsRendered() {
		for i := range out {
			out[i].Evidence = append(out[i].Evidence, "page content is built by JavaScript; checked the HTML the server sends")
		}
	} else {
		out = append(out, h1Findings(h)...)
	}

	if !h.viewport {
		add("medium", "No mobile viewport tag", `Add <meta name="viewport" content="width=device-width, initial-scale=1">`, 0.95)
	}
	// noindex can come from a meta tag (for all robots or Googlebot) or the
	// X-Robots-Tag response header.
	var noindex []string
	for _, r := range h.robots {
		if strings.Contains(r, "noindex") {
			noindex = append(noindex, "meta "+r)
		}
	}
	if hdr := str(cell.Context["robots_header"]); strings.Contains(strings.ToLower(hdr), "noindex") {
		noindex = append(noindex, "X-Robots-Tag header: "+hdr)
	}
	if len(noindex) > 0 && !noindexOK(cell) {
		// Often deliberate (thank-you pages, drafts): flag for review, not as certain.
		add("medium", "Page tells search engines not to index it", "Remove noindex if this page should appear in search results", 0.6, noindex...)
	}
	out = append(out, siteFindings(cell, h)...)
	return out, nil
}

// jsRendered: scripts and almost no visible text in the body.
func (h *headInfo) jsRendered() bool { return h.scripts > 0 && h.bodyText < 50 }

func h1Findings(h *headInfo) []Finding {
	var out []Finding
	add := func(sev, title, fix string, conf float64, evidence ...string) {
		if evidence == nil {
			evidence = []string{}
		}
		out = append(out, Finding{Severity: sev, Title: title, SuggestedFix: fix, Confidence: conf, Evidence: evidence})
	}
	switch len(h.h1) {
	case 0:
		add("medium", "Page has no h1 heading", "Add one <h1> that states what the page is about", 0.9)
	case 1:
	default:
		// Several h1s are valid HTML5 but blur the page's main topic: low confidence, the queen decides.
		add("low", fmt.Sprintf("Page has %d h1 headings", len(h.h1)), "Use a single <h1> for the main topic and <h2> for sections", 0.55, quoteAll(h.h1)...)
	}
	return out
}

func brokenLinks(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	raw, _ := cell.Context["bad_links"].([]any)
	type link struct {
		url      string
		status   int
		err      string
		internal bool
	}
	var hard, soft, blocked []link
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		l := link{url: str(m["url"]), err: str(m["error"])}
		if s, ok := m["status"].(float64); ok {
			l.status = int(s)
		}
		l.internal, _ = m["internal"].(bool)
		switch {
		case l.status == 404 || l.status == 410:
			hard = append(hard, l) // definitely gone
		case l.status == 401 || l.status == 403 || l.status == 429 || l.status == 999:
			blocked = append(blocked, l) // usually bot protection, not a broken link
		default:
			soft = append(soft, l) // 5xx, timeouts, DNS errors: may be temporary
		}
	}
	describe := func(ls []link) []string {
		out := make([]string, 0, len(ls))
		for _, l := range ls {
			where := "external"
			if l.internal {
				where = "internal"
			}
			reason := l.err
			if reason == "" {
				reason = fmt.Sprintf("HTTP %d", l.status)
			}
			out = append(out, fmt.Sprintf("%s → %s (%s)", l.url, reason, where))
		}
		sort.Strings(out)
		return out
	}
	var out []Finding
	if len(hard) > 0 {
		sev := "medium"
		for _, l := range hard {
			if l.internal {
				sev = "high" // a dead link inside your own site
			}
		}
		out = append(out, Finding{Severity: sev, Title: fmt.Sprintf("%d link(s) on this page return 404", len(hard)),
			Evidence: describe(hard), SuggestedFix: "Fix the URL, redirect the old address, or remove the link", Confidence: 0.97})
	}
	if len(soft) > 0 {
		out = append(out, Finding{Severity: "medium", Title: fmt.Sprintf("%d link(s) on this page fail or time out", len(soft)),
			Evidence: describe(soft), SuggestedFix: "Check these links; if the target is down for good, replace or remove them", Confidence: 0.6})
	}
	if len(blocked) > 0 {
		out = append(out, Finding{Severity: "low", Title: fmt.Sprintf("%d link(s) refused the checker", len(blocked)),
			Evidence: describe(blocked), SuggestedFix: "Open these links in a browser; they are probably fine", Confidence: 0.3})
	}
	return out, nil
}

func text(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

func quote(s string) string { return fmt.Sprintf("%q", s) }

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = quote(s)
	}
	return out
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
