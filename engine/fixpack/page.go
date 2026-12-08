package fixpack

import (
	"bytes"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// ---------- seo-tags ----------

func (b *builder) seoTags() {
	page := readPage(b.in.Content)
	w := b.in.Written
	switch {
	case b.has("title"):
		t := strings.TrimSpace(w["title"])
		if t == "" {
			b.step("Write a title of 10-60 characters that says what this page is about, specific to this page; put the brand at the end if there is room.")
			return
		}
		b.replaceOrAdd("Title (in the <head>)", page.titleTag, "<title>"+escape(t)+"</title>")
		if b.has("title tags") {
			b.step("Delete the other <title> tags: a page needs exactly one.")
		}
	case b.has("meta description"):
		d := strings.TrimSpace(w["description"])
		if d == "" {
			b.step("Write a meta description of 50-160 characters: a plain summary of the page that makes a searcher want to click.")
			return
		}
		b.replaceOrAdd("Meta description (in the <head>)", page.descTag, `<meta name="description" content="`+escape(d)+`">`)
	case b.has("viewport"):
		b.html("Add to the <head>", `<meta name="viewport" content="width=device-width, initial-scale=1">`)
	case b.has("not to index"):
		for _, e := range b.in.Evidence {
			if strings.HasPrefix(e, "X-Robots-Tag header") {
				b.rules(unsetRobotsHeader...)
			}
		}
		for _, tag := range page.robotsTags {
			b.replace("Delete this tag from the <head> (only if the page should be found in search)", tag, "")
		}
		b.step("Only do this if the page should appear in search results: noindex is right for carts, log-in pages, thank-you pages and drafts.")
	case b.has("no h1"):
		if h := strings.TrimSpace(w["h1"]); h != "" {
			b.html("Add at the top of the main content", "<h1>"+escape(h)+"</h1>")
		} else {
			b.step("Add one <h1> at the top of the main content that says what the page is about.")
		}
	case b.has("h1 headings"):
		for i, h := range page.h1 {
			if i == 0 {
				continue
			}
			b.replace(fmt.Sprintf("Make h1 number %d a section heading", i+1), h.markup, "<h2>"+h.inner+"</h2>")
		}
		b.step("Keep one <h1> for the page's main topic; the others become <h2> (restyle them with CSS if they must look the same).")
	case b.has("canonical"):
		b.replaceOrAdd("Canonical link (in the <head>)", page.canonicalTag, `<link rel="canonical" href="`+escape(b.in.URL)+`">`)
		b.step("The canonical URL must be an address that answers 200: usually the page's own address.")
	}
}

// replaceOrAdd offers code as a replacement for current, or to add when the
// page has none.
func (b *builder) replaceOrAdd(label, current, code string) {
	if current != "" {
		b.replace(label, current, code)
		return
	}
	b.html(label, code)
}

// ---------- headings ----------

var jump = regexp.MustCompile(`^h(\d) ("(?:[^"\\]|\\.)*") is followed by h(\d) ("(?:[^"\\]|\\.)*")$`)

func (b *builder) headings() {
	switch {
	case b.has("skipped"):
		for _, e := range b.in.Evidence {
			m := jump.FindStringSubmatch(e)
			if m == nil {
				continue
			}
			prev, _ := strconv.Atoi(m[1])
			cur, _ := strconv.Atoi(m[3])
			text := unquote(m[4])
			if text == "" || strings.HasSuffix(text, "…") {
				continue
			}
			b.replace("Change the heading level", fmt.Sprintf("<h%d>%s</h%d>", cur, escape(text), cur),
				fmt.Sprintf("<h%d>%s</h%d>", prev+1, escape(text), prev+1))
		}
		b.step("Headings should go down one level at a time (h2, then h3). Change the level in the HTML and restyle with CSS if it must look smaller.")
	case b.has("empty heading"):
		b.step("Remove the empty heading tags, or put the section's title in them. Screen readers announce empty headings.")
	}
}

// ---------- images ----------

func (b *builder) images() {
	switch {
	case b.has("fail to load"):
		for _, e := range b.in.Evidence {
			u, why := arrowed(e)
			b.step(fmt.Sprintf("%s (%s): upload the file again at this address, or change the image's src to a file that exists.", u, why))
		}
	case b.has(" over "):
		for _, e := range b.in.Evidence {
			if u, _, ok := strings.Cut(e, ": "); ok && isURL(u) {
				b.queued = append(b.queued, u)
			}
		}
		b.imgWhy = "too large"
	}
}

// ---------- links ----------

func (b *builder) brokenLinks() {
	var pairs [][2]string
	var ext, down []string
	for _, e := range b.in.Evidence {
		u, rest := arrowed(e)
		if !isURL(u) {
			continue
		}
		internal := strings.HasSuffix(rest, "(internal)")
		switch {
		case b.has("return 404") && internal && b.sameSite(u):
			if to := closest(u, b.in.Pages); to != "" {
				pairs = append(pairs, [2]string{path(u), path(to)})
				b.replace(fmt.Sprintf("Point the link at a live page (closest match to %s; check it is the right one)", path(u)),
					`href="`+escape(b.written(u))+`"`, `href="`+escape(path(to))+`"`)
			} else {
				b.step(path(u) + " is gone: link to the page that replaced it, or remove the link.")
			}
		case b.has("return 404"):
			ext = append(ext, u)
		case internal:
			down = append(down, u+" → "+strings.TrimSuffix(rest, " (internal)"))
		default:
			ext = append(ext, u)
		}
	}
	if len(pairs) > 0 {
		b.rules(redirectRules(pairs)...)
		b.step("Change the links on this page to the live address (above), and add the redirects so old links from elsewhere still work.")
	}
	for _, u := range ext {
		b.step(u + ": find the new address on that site (or an archived copy), or remove the link.")
	}
	if len(down) > 0 {
		b.in.Evidence = down
		b.hostMessage("Pages on my site return server errors",
			"Some pages on my site answer with server errors or time out, so visitors and search engines cannot open them.",
			"check the server's error log for these addresses and fix the cause",
			"tell me if the site is over a resource limit (memory, processes) on my plan")
		b.step("These pages on your own site fail: check the server's error log, or send the drafted message to your host.")
	}
}

func (b *builder) redirectChains() {
	var pairs [][2]string
	for _, e := range b.in.Evidence {
		chain, _, _ := strings.Cut(e, " (")
		hops := strings.Split(chain, " → ")
		if len(hops) < 3 {
			continue
		}
		first, last := hops[0], hops[len(hops)-1]
		b.replace("Link straight to the final address", `href="`+escape(b.written(first))+`"`, `href="`+escape(path(last))+`"`)
		for _, h := range hops[1 : len(hops)-1] {
			if b.sameSite(h) {
				pairs = append(pairs, [2]string{path(h), path(last)})
			}
		}
		if b.sameSite(first) {
			pairs = append(pairs, [2]string{path(first), path(last)})
		}
	}
	if len(pairs) > 0 {
		b.rules(redirectRules(dedupe(pairs))...)
		b.step("Replace the old redirects with these one-step redirects, so every old address goes straight to the final page.")
	}
}

// ---------- speed, HTTPS, certificates ----------

func (b *builder) speed() {
	switch {
	case b.has("slow to answer"):
		b.rules(cachingRules...)
		b.hostMessage("My site's server is slow to respond",
			"Pages take a long time before the server sends the first byte, so visitors wait before anything appears.",
			"check whether my plan's server is overloaded or limited (CPU, memory, PHP workers)",
			"turn on server-side page caching (or tell me how to on my plan)",
			"suggest a plan or a CDN that would bring the first byte under 0.8 seconds")
		b.step("Turn on page caching (a caching plugin or your host's cache), or put a CDN in front of the site.")
	case b.has("to download"):
		b.rules(compressionRules...)
		b.hostMessage("Pages on my site download slowly",
			"Pages take seconds to download after the server starts sending them.",
			"turn on gzip or Brotli compression for HTML, CSS and JavaScript",
			"check for bandwidth limits or throttling on my plan")
	case b.has("page weight"):
		b.pageImages(100 << 10)
		b.imgWhy = "the heaviest images on the page"
	case b.has("html is heavy"):
		b.rules(compressionRules...)
		b.step("Large HTML usually means inline images (data: URLs), inline scripts or styles, or a very long list: move those into files or split the page.")
	}
}

func (b *builder) https() {
	switch {
	case b.has("not served over https"):
		b.rules(httpsRules...)
		b.hostMessage("Please turn on HTTPS for my site",
			"My site is served over plain HTTP, so browsers mark it as not secure and search engines rank it lower.",
			"issue and install a free certificate (Let's Encrypt) for my domain and its www version, with automatic renewal",
			"redirect every http:// address to the same https:// address")
	default:
		for _, e := range b.in.Evidence {
			_, u, ok := strings.Cut(e, " ")
			if !ok || !strings.HasPrefix(u, "http://") {
				continue
			}
			secure := "https://" + strings.TrimPrefix(u, "http://")
			b.replace("Load it over HTTPS (check the https:// address works first)", b.written(u), secure)
		}
		b.step("If a file is not available over https://, copy it to your own site and link to that copy.")
	}
}

func (b *builder) ssl() {
	switch {
	case b.has("outdated tls"):
		b.rules(tlsRules...)
		b.hostMessage("Please turn off TLS 1.0 and 1.1 on my site",
			"My site still accepts TLS 1.0 or 1.1, which browsers no longer trust.",
			"turn on TLS 1.2 and 1.3 and turn off TLS 1.0 and 1.1")
	case b.has("expired"), b.has("expires"):
		b.hostMessage("My site's HTTPS certificate needs renewing",
			"The HTTPS certificate for my site has expired or is about to, after which browsers show visitors a security warning.",
			"renew the certificate now",
			"turn on automatic renewal so it does not happen again")
	default:
		b.hostMessage("My site's HTTPS certificate is not valid",
			"Browsers reject the HTTPS certificate my site sends, so visitors see a security warning.",
			"reissue the certificate for the exact host name(s) the site uses, including www if used",
			"install it with the full certificate chain (intermediate certificates)")
	}
}

// ---------- browser bees ----------

func (b *builder) lighthouse(_ any) {
	switch {
	case b.has("text compression"):
		b.rules(compressionRules...)
	case b.has("cache policy", "cache lifetimes"):
		b.rules(cachingRules...)
	case b.has("modern formats", "next-gen", "properly size", "efficiently encode", "image delivery", "image elements do not have explicit"):
		b.pageImages(50 << 10)
		b.imgWhy = "images Lighthouse flags"
	case b.has("server response", "document request latency"):
		b.speedHost()
	case b.has("render-blocking"):
		b.step("Load scripts with defer (<script src=\"…\" defer>), and inline only the CSS needed for the top of the page.")
	}
}

func (b *builder) speedHost() {
	b.hostMessage("My site's server is slow to respond",
		"Lighthouse reports a slow initial server response for my pages.",
		"check whether my plan's server is overloaded or limited",
		"turn on server-side page caching")
}

func (b *builder) axe() {
	if b.has("alternate text", "alternative text") {
		b.step("Give each image an alt attribute that says what it shows (alt=\"\" for decorative images). The alt-text bee suggests text for them.")
	}
}

// ---------- AI bees ----------

// pasteSuggestion turns the markup an AI bee wrote into snippets.
func (b *builder) pasteSuggestion() {
	for _, line := range strings.Split(b.in.SuggestedFix, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "<") {
			b.html(labelFor(line), line)
		}
	}
	if b.in.Skill == "alt-text" {
		b.step("Find each image by its src and set its alt attribute to the text above.")
	}
}

func labelFor(tag string) string {
	switch {
	case strings.HasPrefix(tag, "<title"):
		return "Title (in the <head>)"
	case strings.HasPrefix(tag, `<meta name="description"`):
		return "Meta description (in the <head>)"
	case strings.HasPrefix(tag, "<h1"):
		return "Main heading"
	case strings.HasPrefix(tag, "<img"):
		return "Image with alt text"
	}
	return "Paste"
}

func (b *builder) thinContent() {
	if b.has("nearly the same") {
		for _, e := range b.in.Evidence {
			if u, _, ok := strings.Cut(e, ": "); ok && isURL(u) {
				b.html("If this page is a copy of "+u+", point search engines at the original (in this page's <head>)",
					`<link rel="canonical" href="`+escape(u)+`">`)
			}
		}
		b.step("Either merge the two pages (and redirect one to the other), rewrite one so each answers a different question, or keep both and add the canonical link above to the copy.")
	}
}

// ---------- reading the page ----------

type heading struct{ markup, inner string }

type pageInfo struct {
	titleTag, descTag, canonicalTag string
	robotsTags                      []string
	h1                              []heading
}

func readPage(content []byte) pageInfo {
	var p pageInfo
	doc, err := html.Parse(bytes.NewReader(content))
	if err != nil {
		return p
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "title":
				if p.titleTag == "" {
					p.titleTag = render(n)
				}
			case "meta":
				name := strings.ToLower(attr(n, "name"))
				if name == "description" && p.descTag == "" {
					p.descTag = render(n)
				}
				if (name == "robots" || name == "googlebot") && strings.Contains(strings.ToLower(attr(n, "content")), "noindex") {
					p.robotsTags = append(p.robotsTags, render(n))
				}
			case "link":
				if strings.EqualFold(attr(n, "rel"), "canonical") && p.canonicalTag == "" {
					p.canonicalTag = render(n)
				}
			case "h1":
				var inner bytes.Buffer
				for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
					html.Render(&inner, ch) //nolint:errcheck // bytes.Buffer
				}
				p.h1 = append(p.h1, heading{render(n), inner.String()})
			case "script", "style":
				return
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return p
}

func render(n *html.Node) string {
	var b bytes.Buffer
	html.Render(&b, n) //nolint:errcheck // bytes.Buffer
	return b.String()
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

// attrValue returns how abs is written in the page (an href or src may be
// relative); abs itself when it is not found.
func (b *builder) written(abs string) string { return attrValue(b.in.Content, b.in.URL, abs) }

func attrValue(content []byte, pageURL, abs string) string {
	target, err := url.Parse(abs)
	if err != nil || len(content) == 0 {
		return abs
	}
	doc, err := html.Parse(bytes.NewReader(content))
	if err != nil {
		return abs
	}
	base := baseOf(doc)
	if page, err := url.Parse(pageURL); err == nil {
		if base == nil {
			base = page
		} else {
			base = page.ResolveReference(base)
		}
	}
	found := ""
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != "" {
			return
		}
		if n.Type == html.ElementNode {
			for _, a := range n.Attr {
				if a.Key != "href" && a.Key != "src" && a.Key != "action" && a.Key != "data" {
					continue
				}
				v := strings.TrimSpace(a.Val)
				var u *url.URL
				if base != nil {
					u, err = base.Parse(v)
				} else {
					u, err = url.Parse(v)
				}
				if err == nil && (u.String() == target.String() || (u.Host == "" && u.Path == target.Path && u.RawQuery == target.RawQuery)) {
					found = a.Val
					return
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	if found == "" {
		return abs
	}
	return found
}

func baseOf(doc *html.Node) *url.URL {
	var out *url.URL
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if out != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "base" {
			out, _ = url.Parse(attr(n, "href"))
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return out
}

// closest picks the live page whose address is most like a broken one: the
// most words in common in the path, then the longest shared folder. "" when
// nothing shares a word.
func closest(broken string, pages []string) string {
	bu, err := url.Parse(broken)
	if err != nil {
		return ""
	}
	want := words(bu.Path)
	best, bestScore := "", 0.0
	for _, p := range pages {
		pu, err := url.Parse(p)
		if err != nil || !strings.EqualFold(pu.Host, bu.Host) || pu.Path == bu.Path {
			continue
		}
		have := words(pu.Path)
		common := 0
		for w := range want {
			if have[w] {
				common++
			}
		}
		if common == 0 {
			continue
		}
		score := float64(common)/float64(len(want)+len(have)-common) + 0.01*float64(sharedDirs(bu.Path, pu.Path))
		if score > bestScore {
			best, bestScore = p, score
		}
	}
	return best
}

var splitter = regexp.MustCompile(`[^\p{L}\p{N}]+`)

func words(p string) map[string]bool {
	out := map[string]bool{}
	for _, w := range splitter.Split(strings.ToLower(p), -1) {
		switch w {
		case "", "html", "htm", "php", "aspx", "index", "www":
			continue
		}
		out[w] = true
	}
	return out
}

func sharedDirs(a, b string) int {
	as, bs := strings.Split(a, "/"), strings.Split(b, "/")
	n := 0
	for i := 0; i < len(as)-1 && i < len(bs)-1 && as[i] == bs[i]; i++ {
		n++
	}
	return n
}

func dedupe(pairs [][2]string) [][2]string {
	seen := map[[2]string]bool{}
	out := pairs[:0]
	for _, p := range pairs {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
