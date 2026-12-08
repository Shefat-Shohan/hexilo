// Package fixpack builds the fix pack for a confirmed website finding (plan
// v0.6, "Fix packs"): what a site owner or their developer needs to fix it on
// any website, without the engine touching the site.
//
// A pack can hold:
//
//   - HTML: ready-to-paste markup (a title, meta tags, headings, alt text)
//   - Files: downloads (optimised images, a corrected robots.txt or sitemap.xml)
//   - Server: Apache (.htaccess) and Nginx rules (redirects, HTTPS, caching,
//     compression, headers)
//   - HostMessage: a drafted message to the hosting company, for problems
//     only the host can fix (a slow or failing server, certificates, TLS)
//   - Steps: plain instructions, always present
//
// Everything is built by rules from the finding, the crawler's facts and the
// page itself. Text that needs writing (a new title) is passed in, written by
// the bee model beforehand.
package fixpack

import (
	"context"
	"net/url"
	"regexp"
	"strings"
)

// Pack is a fix pack.
type Pack struct {
	HTML        []Snippet `json:"html,omitempty"`
	Files       []File    `json:"files,omitempty"`
	Server      []Rule    `json:"server,omitempty"`
	HostMessage *Message  `json:"host_message,omitempty"`
	Steps       []string  `json:"steps"`
}

// Snippet is markup to paste. Replace, when set, is the markup it replaces.
type Snippet struct {
	Label   string `json:"label"`
	Code    string `json:"code"`
	Replace string `json:"replace,omitempty"`
}

// File is a download, stored by Deps.Save under its name.
type File struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	MIME     string `json:"mime"`
	Bytes    int    `json:"bytes"`
	Original int    `json:"original_bytes,omitempty"` // the file it replaces, when smaller is the point
}

// Rule is a server configuration snippet.
type Rule struct {
	Server string `json:"server"` // "apache" or "nginx"
	Label  string `json:"label"`
	Code   string `json:"code"`
}

// Message is a drafted message to the hosting company.
type Message struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// Ready reports whether the pack has something ready to use beyond steps.
func (p *Pack) Ready() bool {
	return p != nil && (len(p.HTML) > 0 || len(p.Files) > 0 || len(p.Server) > 0 || p.HostMessage != nil)
}

// Input is the finding and what is known about its cell.
type Input struct {
	URL          string // the cell: a page, robots.txt or the sitemap
	CellType     string // page, robots or sitemap
	Skill, Title string
	Evidence     []string
	SuggestedFix string
	Context      map[string]any
	Content      []byte   // the page HTML, robots.txt or sitemap as fetched
	Pages        []string // the site's live pages (crawled, 2xx)
	// Written holds text the bee model wrote for this finding: "title",
	// "description" or "h1". Missing keys fall back to rules.
	Written map[string]string
}

// Deps are the side effects a pack may need. Any may be nil.
type Deps struct {
	FetchImage func(ctx context.Context, url string) ([]byte, string, error)
	// Save stores a file of the pack under its name.
	Save func(ctx context.Context, name string, data []byte) error
	// WebP encodes an image as WebP (nil: no WebP copies).
	WebP func(ctx context.Context, data []byte, quality int) ([]byte, error)
}

// Build returns the pack for one finding. It never fails: whatever cannot be
// built is left to the steps.
func Build(ctx context.Context, in Input, d Deps) *Pack {
	p := &Pack{}
	b := &builder{in: in, d: d, p: p, title: strings.ToLower(in.Title)}
	switch in.Skill {
	case "seo-tags":
		b.seoTags()
	case "headings":
		b.headings()
	case "images":
		b.images()
	case "broken-links":
		b.brokenLinks()
	case "redirect-chains":
		b.redirectChains()
	case "speed":
		b.speed()
	case "https":
		b.https()
	case "ssl":
		b.ssl()
	case "robots-txt":
		b.robots()
	case "sitemap":
		b.sitemap()
	case "lighthouse":
		b.lighthouse(ctx)
	case "axe":
		b.axe()
	case "title-match", "rewrites", "alt-text":
		b.pasteSuggestion()
	case "thin-content":
		b.thinContent()
	}
	b.finish(ctx)
	return p
}

type builder struct {
	in     Input
	d      Deps
	p      *Pack
	title  string   // lower case
	queued []string // image URLs to optimise, filled by the cases
	imgWhy string
}

func (b *builder) has(words ...string) bool {
	for _, w := range words {
		if strings.Contains(b.title, w) {
			return true
		}
	}
	return false
}

func (b *builder) html(label, code string) {
	b.p.HTML = append(b.p.HTML, Snippet{Label: label, Code: code})
}
func (b *builder) step(s string)   { b.p.Steps = append(b.p.Steps, s) }
func (b *builder) rules(r ...Rule) { b.p.Server = append(b.p.Server, r...) }
func (b *builder) replace(label, old, new string) {
	b.p.HTML = append(b.p.HTML, Snippet{Label: label, Code: new, Replace: old})
}

// finish optimises collected images and makes sure there is at least one step.
func (b *builder) finish(ctx context.Context) {
	if len(b.queued) > 0 {
		b.optimise(ctx)
	}
	if fix := strings.TrimSpace(b.in.SuggestedFix); fix != "" && len(b.p.Steps) == 0 {
		b.step(fix)
	}
	if len(b.p.Steps) == 0 {
		b.step("Fix: " + b.in.Title)
	}
}

// ---------- helpers ----------

// origin returns scheme://host of the cell's URL.
func (b *builder) origin() string {
	u, err := url.Parse(b.in.URL)
	if err != nil || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// sameSite reports whether raw is on the cell's host.
func (b *builder) sameSite(raw string) bool {
	u, err := url.Parse(raw)
	o, err2 := url.Parse(b.in.URL)
	return err == nil && err2 == nil && strings.EqualFold(u.Host, o.Host)
}

// path returns the path and query of raw ("/a?b=1").
func path(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p
}

// arrowed splits evidence of the form "url → reason" into the URL.
func arrowed(ev string) (string, string) {
	a, b, ok := strings.Cut(ev, " → ")
	if !ok {
		return strings.TrimSpace(ev), ""
	}
	return strings.TrimSpace(a), strings.TrimSpace(b)
}

var quoted = regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`)

// unquote returns the first Go-quoted string in s.
func unquote(s string) string {
	m := quoted.FindStringSubmatch(s)
	if m == nil {
		return ""
	}
	return strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(m[1])
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int {
	f, _ := v.(float64)
	return int(f)
}

func escape(s string) string {
	return strings.NewReplacer(`&`, "&amp;", `"`, "&quot;", `<`, "&lt;", `>`, "&gt;").Replace(s)
}

func isURL(s string) bool { return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") }
