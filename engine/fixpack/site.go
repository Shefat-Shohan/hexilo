package fixpack

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// ---------- robots.txt ----------

var robotsFields = []string{"user-agent", "allow", "disallow", "sitemap", "crawl-delay"}

// robots builds a corrected robots.txt that fixes every problem the robots
// cell recorded, so each robots finding offers the same file.
func (b *builder) robots() {
	ctx := b.in.Context
	if num(ctx["status"]) >= 400 && !b.has("blocks", "line", "rule", "sitemap", "wait") {
		b.step("Upload a robots.txt to the site root (a missing one is fine for search engines; an error page is not).")
		return
	}
	text, changes := fixRobots(string(b.in.Content), robotsFacts{
		unknown:  strs(ctx["unknown"]),
		orphans:  strs(ctx["orphans"]),
		assets:   strs(ctx["blocked_assets"]),
		sitemap:  len(strs(ctx["sitemaps"])) == 0,
		delay:    num(ctx["crawl_delay"]) > 10,
		blockAll: b.has("whole site"),
		origin:   b.origin(),
	})
	if b.has("500 kb") {
		b.step("Shorten robots.txt: Google reads only the first 500 KB. Group rules with wildcards (Disallow: /search*) instead of listing every address.")
	}
	if len(changes) == 0 {
		return
	}
	b.file("robots.txt", "Corrected robots.txt", "text/plain", []byte(text), 0)
	for _, c := range changes {
		b.step(c)
	}
	b.step("Upload it to the site root (" + b.origin() + "/robots.txt), replacing the current file, then check it in Google Search Console's robots.txt report.")
}

type robotsFacts struct {
	unknown, orphans, assets []string
	sitemap, delay, blockAll bool
	origin                   string
}

func fixRobots(body string, f robotsFacts) (string, []string) {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	var changes []string
	unknown := map[string]bool{}
	for _, u := range f.unknown {
		unknown[strings.TrimSpace(u)] = true
	}
	var out []string
	inGroup := false
	orphansMoved := false
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		field, value, hasColon := strings.Cut(line, ":")
		field = strings.ToLower(strings.TrimSpace(field))
		value = strings.TrimSpace(value)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
			out = append(out, raw)
			continue
		case unknown[line]:
			if fixed := nearest(field); hasColon && fixed != "" {
				out = append(out, canonicalField(fixed)+": "+value)
				changes = append(changes, fmt.Sprintf("Fixed the misspelled line %q.", line))
				if fixed == "user-agent" {
					inGroup = true
				}
				continue
			}
			out = append(out, "# "+line+"  (crawlers ignore this line)")
			changes = append(changes, fmt.Sprintf("Turned %q into a comment: crawlers ignore it.", line))
			continue
		}
		switch field {
		case "user-agent":
			inGroup = true
		case "allow", "disallow", "crawl-delay":
			if !inGroup && !orphansMoved {
				out = append(out, "User-agent: *")
				inGroup, orphansMoved = true, true
				changes = append(changes, "Added \"User-agent: *\" before the rules that had no group, so crawlers apply them.")
			}
			if field == "crawl-delay" && f.delay {
				out = append(out, "# "+line+"  (Google ignores Crawl-delay; long delays slow other crawlers down)")
				changes = append(changes, "Turned the long Crawl-delay into a comment.")
				continue
			}
			if field == "disallow" && f.blockAll && value == "/" {
				out = append(out, "# "+line+"  (this blocked the whole site)")
				changes = append(changes, "Removed \"Disallow: /\", which kept search engines out of the whole site. Keep it only on a staging site.")
				continue
			}
		}
		out = append(out, raw)
	}

	if len(f.assets) > 0 {
		out = allowAssets(out, f.assets)
		changes = append(changes, fmt.Sprintf("Allowed %d stylesheet(s) and script(s) Google needs to render your pages.", len(f.assets)))
	}
	if f.sitemap && f.origin != "" {
		for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
			out = out[:len(out)-1]
		}
		out = append(out, "", "Sitemap: "+f.origin+"/sitemap.xml")
		changes = append(changes, "Added a Sitemap line (check that "+f.origin+"/sitemap.xml exists; the sitemap finding has one to download if not).")
	}
	text := strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"
	return text, changes
}

// allowAssets adds an Allow line for each blocked asset to every group that
// has a Disallow covering it. The longer Allow wins over the shorter Disallow.
func allowAssets(lines []string, assets []string) []string {
	var paths []string
	for _, a := range assets {
		if u, err := url.Parse(a); err == nil && u.Path != "" {
			paths = append(paths, u.EscapedPath())
		}
	}
	sort.Strings(paths)
	type group struct{ start, agentsEnd int }
	var groups []group
	var disallows [][]string
	for i := 0; i < len(lines); i++ {
		field, value, _ := strings.Cut(strings.TrimSpace(lines[i]), ":")
		if strings.EqualFold(strings.TrimSpace(field), "user-agent") {
			g := group{start: i, agentsEnd: i}
			for i+1 < len(lines) {
				f, _, _ := strings.Cut(strings.TrimSpace(lines[i+1]), ":")
				if !strings.EqualFold(strings.TrimSpace(f), "user-agent") {
					break
				}
				i++
				g.agentsEnd = i
			}
			groups = append(groups, g)
			disallows = append(disallows, nil)
			continue
		}
		if strings.EqualFold(strings.TrimSpace(field), "disallow") && len(groups) > 0 {
			disallows[len(disallows)-1] = append(disallows[len(disallows)-1], strings.TrimSpace(value))
		}
	}
	// Insert from the last group so earlier indexes stay valid.
	for gi := len(groups) - 1; gi >= 0; gi-- {
		var add []string
		for _, p := range paths {
			for _, d := range disallows[gi] {
				if d != "" && strings.HasPrefix(p, strings.TrimSuffix(d, "*")) {
					add = append(add, "Allow: "+p)
					break
				}
			}
		}
		if len(add) == 0 {
			continue
		}
		at := groups[gi].agentsEnd + 1
		lines = append(lines[:at], append(add, lines[at:]...)...)
	}
	return lines
}

// nearest returns the robots field a misspelled one was meant to be.
func nearest(field string) string {
	best, bestD := "", 3
	for _, k := range robotsFields {
		if d := distance(field, k); d < bestD {
			best, bestD = k, d
		}
	}
	return best
}

func canonicalField(f string) string {
	switch f {
	case "user-agent":
		return "User-agent"
	case "crawl-delay":
		return "Crawl-delay"
	}
	return strings.ToUpper(f[:1]) + f[1:]
}

// distance is the Levenshtein distance.
func distance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// ---------- sitemap ----------

var locRe = regexp.MustCompile(`(?s)<loc>\s*(.*?)\s*</loc>`)

// sitemap builds a corrected sitemap.xml: the listed URLs without the broken,
// blocked and off-site ones, redirected ones replaced by where they end up,
// and live pages the crawl found that were missing from it.
func (b *builder) sitemap() {
	ctx := b.in.Context
	body := string(b.in.Content)
	isIndex := strings.Contains(body, "<sitemapindex")
	bad := map[string]bool{}
	moved := map[string]string{}
	for _, r := range anyList(ctx["problems"]) {
		m, _ := r.(map[string]any)
		u := str(m["url"])
		if hops := strs(m["redirects"]); len(hops) > 0 && num(m["status"]) < 400 && str(m["error"]) == "" {
			moved[u] = hops[len(hops)-1]
			continue
		}
		bad[u] = true
	}
	for _, u := range strs(ctx["blocked"]) {
		bad[u] = true
	}

	var urls []string
	seen := map[string]bool{}
	add := func(u string) {
		if u != "" && !seen[u] && !bad[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}
	listed := 0
	if !isIndex && b.has("answer with an error", "redirect", "blocked", "another host") {
		for _, m := range locRe.FindAllStringSubmatch(body, -1) {
			u := strings.TrimSpace(unescapeXML(m[1]))
			listed++
			if to, ok := moved[u]; ok {
				u = to
			}
			if b.sameSite(u) {
				add(u)
			}
		}
	}
	missing := 0
	for _, p := range b.in.Pages {
		if !seen[p] && !bad[p] {
			missing++
		}
		add(p)
	}
	if len(urls) == 0 {
		return
	}
	var x strings.Builder
	x.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
	for _, u := range urls {
		fmt.Fprintf(&x, "  <url><loc>%s</loc></url>\n", escapeXML(u))
	}
	x.WriteString("</urlset>\n")
	b.file("sitemap.xml", "Corrected sitemap.xml", "application/xml", []byte(x.String()), 0)
	switch {
	case listed > 0:
		b.step(fmt.Sprintf("This is your sitemap (%d URLs) with the broken, blocked and off-site URLs removed, redirected URLs replaced by their final address, and %d live page(s) the crawl found added.", listed, missing))
	case isIndex:
		b.step("Your sitemap is an index of several files; this one lists the pages the crawl found. Fix the listed URLs in your sitemap generator instead if your site has more pages.")
	default:
		b.step(fmt.Sprintf("This sitemap lists the %d live pages the crawl found. If your site has more pages, generate the sitemap with your CMS or a sitemap plugin instead.", len(urls)))
	}
	b.step("Upload it as " + b.origin() + "/sitemap.xml, then submit it in Google Search Console (Sitemaps).")
	if b.has("no xml sitemap") {
		b.html("Add this line to robots.txt", "Sitemap: "+b.origin()+"/sitemap.xml")
	}
}

func escapeXML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

func unescapeXML(s string) string {
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'").Replace(s)
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func strs(v any) []string {
	var out []string
	for _, x := range anyList(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
