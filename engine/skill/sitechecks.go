package skill

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
)

// The remaining plan v0.6 Phase 2 rule bees: response time and page weight
// (speed), HTTPS and mixed content (https), the certificate (ssl) and
// robots.txt (robots-txt). Like the Phase 1 bees they read the HTML or what
// the crawler stored, and need no network.
func phase2Builtins() []*Skill {
	return []*Skill{
		{
			Name:        "speed",
			Description: "Slow server answers and heavy pages (HTML plus images)",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     5 * time.Second,
			fn:          speedCheck,
		},
		{
			Name:        "https",
			Description: "Pages not served over HTTPS, and insecure (http://) scripts, styles, media and forms on HTTPS pages",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     10 * time.Second,
			fn:          httpsCheck,
		},
		{
			Name:        "ssl",
			Description: "The HTTPS certificate: refused, expired or expiring soon, and old TLS versions (checked on the start page)",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"page"},
			Timeout:     5 * time.Second,
			fn:          sslCheck,
		},
		{
			Name:        "robots-txt",
			Description: "robots.txt: blocking the site or the files Google needs to render it, lines crawlers ignore, no Sitemap line",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"robots"},
			Timeout:     5 * time.Second,
			fn:          robotsCheck,
		},
	}
}

// ---------- speed ----------

// Thresholds follow Google's guidance for server response time (good up to
// 0.8 s, poor over 1.8 s) and common page-weight budgets.
const (
	ttfbSlow       = 800 * time.Millisecond
	ttfbVerySlow   = 1800 * time.Millisecond
	downloadSlow   = 3 * time.Second
	heavyHTML      = 500 << 10
	heavyPage      = 3 << 20
	veryHeavyPage  = 6 << 20
	bytesPerMB     = 1 << 20
	speedCaveatMsg = "measured once by the crawler, from the swarm's server; a slow answer may be a one-off"
)

func speedCheck(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	ctx := cell.Context
	var out []Finding
	ttfb := time.Duration(intOf(ctx["ttfb_ms"])) * time.Millisecond
	total := time.Duration(intOf(ctx["fetch_ms"])) * time.Millisecond
	switch {
	case ttfb > ttfbVerySlow:
		out = append(out, Finding{Severity: "medium", Title: fmt.Sprintf("Server is slow to answer (%.1f s to the first byte)", ttfb.Seconds()),
			Evidence: []string{speedCaveatMsg}, Confidence: 0.75,
			SuggestedFix: "Cache the page (a page cache or CDN), and look for slow database queries or plugins on this page"})
	case ttfb > ttfbSlow:
		out = append(out, Finding{Severity: "low", Title: fmt.Sprintf("Server is slow to answer (%.1f s to the first byte)", ttfb.Seconds()),
			Evidence: []string{speedCaveatMsg}, Confidence: 0.6,
			SuggestedFix: "Cache the page (a page cache or CDN) so the server does not build it for every visitor"})
	}
	if total > downloadSlow && total-ttfb > downloadSlow/2 {
		out = append(out, Finding{Severity: "medium", Title: fmt.Sprintf("Page takes %.1f s to download", total.Seconds()),
			Evidence:   []string{fmt.Sprintf("%.1f s to the first byte, %.1f s in all for %s of HTML", ttfb.Seconds(), total.Seconds(), size(intOf(ctx["bytes"]))), speedCaveatMsg},
			Confidence: 0.7, SuggestedFix: "Turn on compression (gzip or Brotli) and check the host's bandwidth limits"})
	}

	htmlBytes := intOf(ctx["bytes"])
	weight, counted := htmlBytes, 0
	var biggest []string
	if imgs, ok := ctx["images"].([]any); ok {
		for _, r := range imgs {
			m, _ := r.(map[string]any)
			if b := intOf(m["bytes"]); b > 0 {
				weight += b
				counted++
				if b > 500<<10 {
					biggest = append(biggest, fmt.Sprintf("%s (%s)", str(m["url"]), size(b)))
				}
			}
		}
	}
	if weight > heavyPage {
		sev := "low"
		if weight > veryHeavyPage {
			sev = "medium"
		}
		ev := []string{fmt.Sprintf("HTML %s plus %d image(s); scripts, styles and fonts not counted", size(htmlBytes), counted)}
		out = append(out, Finding{Severity: sev, Title: fmt.Sprintf("Page weight is %.1f MB (HTML and images)", float64(weight)/bytesPerMB),
			Evidence: capList(append(ev, biggest...)), Confidence: 0.85,
			SuggestedFix: "Resize and compress the largest images (WebP or AVIF, no wider than they are shown) and load images below the fold lazily"})
	} else if htmlBytes > heavyHTML {
		out = append(out, Finding{Severity: "low", Title: fmt.Sprintf("Page HTML is heavy (%s)", size(htmlBytes)),
			Evidence: []string{"usually inline data, scripts or repeated markup"}, Confidence: 0.8,
			SuggestedFix: "Move inline scripts and data into cached files, and paginate long lists"})
	}
	return out, nil
}

func size(b int) string {
	if b >= bytesPerMB {
		return fmt.Sprintf("%.1f MB", float64(b)/bytesPerMB)
	}
	return fmt.Sprintf("%d KB", b>>10)
}

// ---------- https ----------

func httpsCheck(_ context.Context, cell Cell, content []byte) ([]Finding, error) {
	page, err := url.Parse(str(cell.Context["url"]))
	if err != nil || page.Host == "" {
		return nil, nil
	}
	if page.Scheme == "http" {
		if localHost(page.Hostname()) {
			return nil, nil // a development or test server: HTTPS is not expected
		}
		return []Finding{{Severity: "medium", Title: "Page is not served over HTTPS",
			Evidence:     []string{page.String()},
			SuggestedFix: "Get a free certificate (Let's Encrypt or your host's), serve every page over HTTPS and redirect http:// to https://",
			Confidence:   0.95}}, nil
	}
	if page.Scheme != "https" {
		return nil, nil
	}
	doc, err := html.Parse(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	var active, passive, forms []string
	seen := map[string]bool{}
	note := func(list *[]string, what, ref string) {
		u, err := page.Parse(strings.TrimSpace(ref))
		if err != nil || u.Scheme != "http" || seen[u.String()] {
			return
		}
		seen[u.String()] = true
		*list = append(*list, what+" "+u.String())
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script":
				note(&active, "script", getAttr(n, "src"))
			case "link":
				if hasRel(getAttr(n, "rel"), "stylesheet") {
					note(&active, "stylesheet", getAttr(n, "href"))
				}
			case "iframe", "frame":
				note(&active, "frame", getAttr(n, "src"))
			case "object":
				note(&active, "object", getAttr(n, "data"))
			case "embed":
				note(&active, "embed", getAttr(n, "src"))
			case "img", "audio", "video", "source", "track":
				note(&passive, n.Data, getAttr(n, "src"))
			case "form":
				note(&forms, "form", getAttr(n, "action"))
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)

	var out []Finding
	if len(active) > 0 {
		out = append(out, Finding{Severity: "high",
			Title:        fmt.Sprintf("%d insecure (http://) script(s), style(s) or frame(s) on an HTTPS page", len(active)),
			Evidence:     capList(active),
			SuggestedFix: "Load them over https:// (or from your own site); browsers block them, so parts of the page break",
			Confidence:   0.95})
	}
	if len(passive) > 0 {
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("%d insecure (http://) image(s) or media file(s) on an HTTPS page", len(passive)),
			Evidence:     capList(passive),
			SuggestedFix: "Change these addresses to https://; browsers mark the page as not fully secure, or upgrade and may fail to load them",
			Confidence:   0.9})
	}
	if len(forms) > 0 {
		out = append(out, Finding{Severity: "high",
			Title:        fmt.Sprintf("%d form(s) on an HTTPS page send data over plain HTTP", len(forms)),
			Evidence:     capList(forms),
			SuggestedFix: "Point the form at an https:// address so what visitors type is encrypted",
			Confidence:   0.95})
	}
	return out, nil
}

// localHost: development and test hosts, where plain HTTP is expected.
func localHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(host, "."))
	if h == "localhost" || h == "host.docker.internal" {
		return true
	}
	for _, s := range []string{".localhost", ".local", ".test", ".internal", ".invalid", ".example"} {
		if strings.HasSuffix(h, s) {
			return true
		}
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return false
}

func hasRel(rel, token string) bool {
	for _, t := range strings.Fields(strings.ToLower(rel)) {
		if t == token {
			return true
		}
	}
	return false
}

// ---------- ssl ----------

// now is replaced in tests.
var now = time.Now

func sslCheck(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	t, ok := cell.Context["tls"].(map[string]any)
	if !ok {
		return nil, nil // not the start page, or not HTTPS
	}
	host := str(t["host"])
	if e := str(t["error"]); e != "" {
		return []Finding{{Severity: "critical", Title: "HTTPS certificate is not valid",
			Evidence: []string{host + ": " + e}, Confidence: 0.95,
			SuggestedFix: "Renew or reissue the certificate for this exact host name (with the full chain) and install it"}}, nil
	}
	var out []Finding
	if end, err := time.Parse(time.RFC3339, str(t["not_after"])); err == nil {
		days := int(end.Sub(now()).Hours() / 24)
		ev := []string{fmt.Sprintf("%s: issued by %s, valid until %s", host, str(t["issuer"]), end.Format("2 Jan 2006"))}
		fix := "Renew the certificate, and turn on automatic renewal (most hosts and Let's Encrypt clients do this)"
		switch {
		case days < 0:
			out = append(out, Finding{Severity: "critical", Title: fmt.Sprintf("HTTPS certificate expired %d day(s) ago", -days), Evidence: ev, SuggestedFix: fix, Confidence: 0.98})
		case days <= 14:
			out = append(out, Finding{Severity: "high", Title: fmt.Sprintf("HTTPS certificate expires in %d day(s)", days), Evidence: ev, SuggestedFix: fix, Confidence: 0.95})
		case days <= 30:
			out = append(out, Finding{Severity: "medium", Title: fmt.Sprintf("HTTPS certificate expires in %d day(s)", days), Evidence: ev, SuggestedFix: fix, Confidence: 0.85})
		}
	}
	if p := str(t["protocol"]); p == "TLS 1.0" || p == "TLS 1.1" {
		out = append(out, Finding{Severity: "medium", Title: "Site uses an outdated TLS version (" + p + ")",
			Evidence: []string{host + " answered with " + p}, Confidence: 0.9,
			SuggestedFix: "Turn on TLS 1.2 and 1.3 on the server and turn off TLS 1.0 and 1.1"})
	}
	return out, nil
}

// ---------- robots.txt ----------

const (
	robotsMaxBytes = 500 << 10 // Google reads the first 500 KiB
	robotsSlowWait = 10        // seconds of Crawl-delay
)

func robotsCheck(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	ctx := cell.Context
	status := intOf(ctx["status"])
	switch {
	case status == 404 || status == 410:
		return nil, nil // no robots.txt means "crawl everything": fine
	case status != 200:
		return []Finding{{Severity: "low", Title: fmt.Sprintf("robots.txt answers HTTP %d", status),
			Evidence: []string{str(ctx["url"])}, Confidence: 0.7,
			SuggestedFix: "Serve robots.txt with status 200, or 404 if you have none; other answers confuse crawlers"}}, nil
	}
	var out []Finding
	switch {
	case ctx["blocks_all"] == true:
		out = append(out, Finding{Severity: "critical", Title: "robots.txt blocks all search engines from the whole site",
			Evidence: []string{"User-agent: * with Disallow: /"}, Confidence: 0.9,
			SuggestedFix: "Remove \"Disallow: /\" unless the site really must stay out of search (a staging site)"})
	case ctx["blocks_googlebot"] == true:
		out = append(out, Finding{Severity: "critical", Title: "robots.txt blocks Googlebot from the whole site",
			Evidence: []string{"the Googlebot group disallows /"}, Confidence: 0.9,
			SuggestedFix: "Remove \"Disallow: /\" from the Googlebot group"})
	}
	if assets := strs(ctx["blocked_assets"]); len(assets) > 0 {
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("robots.txt blocks %d stylesheet(s) or script(s) Google needs to render pages", len(assets)),
			Evidence:     capList(assets),
			SuggestedFix: "Allow these files (or their folder) in robots.txt so Google sees pages as visitors do",
			Confidence:   0.9})
	}
	if lines := strs(ctx["unknown"]); len(lines) > 0 {
		out = append(out, Finding{Severity: "low",
			Title:        fmt.Sprintf("robots.txt has %d line(s) crawlers ignore", len(lines)),
			Evidence:     capList(lines),
			SuggestedFix: "Fix the spelling (User-agent, Allow, Disallow, Sitemap) and use one \"Field: value\" per line",
			Confidence:   0.9})
	}
	if lines := strs(ctx["orphans"]); len(lines) > 0 {
		out = append(out, Finding{Severity: "low",
			Title:        fmt.Sprintf("robots.txt has %d rule(s) outside any User-agent group", len(lines)),
			Evidence:     capList(lines),
			SuggestedFix: "Put a \"User-agent: *\" line above these rules, or they apply to no crawler",
			Confidence:   0.85})
	}
	if len(strs(ctx["sitemaps"])) == 0 {
		out = append(out, Finding{Severity: "low", Title: "robots.txt does not name the sitemap",
			Evidence: []string{str(ctx["url"])}, Confidence: 0.7,
			SuggestedFix: "Add a line such as \"Sitemap: https://your-site/sitemap.xml\" so every search engine finds it"})
	}
	if d, _ := ctx["crawl_delay"].(float64); d > robotsSlowWait {
		out = append(out, Finding{Severity: "low", Title: fmt.Sprintf("robots.txt asks crawlers to wait %.0f s between requests", d),
			Evidence: []string{"Crawl-delay slows Bing and others; a big site may never be fully indexed"}, Confidence: 0.6,
			SuggestedFix: "Lower or remove Crawl-delay unless the server really cannot keep up"})
	}
	if b := intOf(ctx["bytes"]); b > robotsMaxBytes {
		out = append(out, Finding{Severity: "medium", Title: fmt.Sprintf("robots.txt is %s; Google reads only the first 500 KB", size(b)),
			Evidence: []string{str(ctx["url"])}, Confidence: 0.9, SuggestedFix: "Shorten it: group rules with wildcards"})
	}
	return out, nil
}
