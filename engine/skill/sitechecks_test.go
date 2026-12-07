package skill

import (
	"context"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, fn BuiltinFunc, ctxJSON, content string) string {
	t.Helper()
	cell := sitemapCell(t, ctxJSON)
	out, err := fn(context.Background(), cell, []byte(content))
	if err != nil {
		t.Fatal(err)
	}
	return joinTitles(out)
}

func expect(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in %q", w, got)
		}
	}
}

func TestSpeedCheck(t *testing.T) {
	expect(t, run(t, speedCheck, `{"ttfb_ms": 2100, "fetch_ms": 2200, "bytes": 30000}`, ""), "Server is slow to answer (2.1 s")
	expect(t, run(t, speedCheck, `{"ttfb_ms": 40, "fetch_ms": 5200, "bytes": 30000}`, ""), "Page takes 5.2 s to download")
	expect(t, run(t, speedCheck, `{"ttfb_ms": 40, "fetch_ms": 60, "bytes": 20000,
		"images": [{"url": "a.jpg", "bytes": 1800000}, {"url": "b.jpg", "bytes": 1700000}]}`, ""), "Page weight is 3.4 MB")
	expect(t, run(t, speedCheck, `{"ttfb_ms": 40, "fetch_ms": 60, "bytes": 700000}`, ""), "Page HTML is heavy (683 KB)")
	if got := run(t, speedCheck, `{"ttfb_ms": 120, "fetch_ms": 300, "bytes": 30000, "images": [{"url": "a.jpg", "bytes": 90000}]}`, ""); got != "" {
		t.Errorf("fast light page: %q", got)
	}
}

func TestHTTPSCheck(t *testing.T) {
	expect(t, run(t, httpsCheck, `{"url": "http://shop.example.com/"}`, "<p>hi</p>"), "Page is not served over HTTPS")
	for _, local := range []string{"http://localhost:8080/", "http://host.docker.internal:8101/", "http://192.168.1.5/", "http://site.test/"} {
		if got := run(t, httpsCheck, `{"url": "`+local+`"}`, "<p>hi</p>"); got != "" {
			t.Errorf("%s: %q", local, got)
		}
	}
	page := `<html><head><link rel="stylesheet" href="http://cdn.example.com/a.css"><script src="http://cdn.example.com/a.js"></script>
		<script src="https://cdn.example.com/ok.js"></script><script src="/local.js"></script></head>
		<body><img src="http://img.example.com/x.jpg"><img src="//img.example.com/y.jpg"><video><source src="http://v.example.com/a.mp4"></video>
		<form action="http://shop.example.com/login"></form><a href="http://other.example.com/">links are fine</a></body></html>`
	got := run(t, httpsCheck, `{"url": "https://shop.example.com/"}`, page)
	expect(t, got, "2 insecure (http://) script(s), style(s) or frame(s) on an HTTPS page",
		"2 insecure (http://) image(s) or media file(s) on an HTTPS page", "1 form(s) on an HTTPS page send data over plain HTTP")
}

func TestSSLCheck(t *testing.T) {
	defer func(f func() time.Time) { now = f }(now)
	now = func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) }
	tls := func(notAfter, proto string) string {
		return `{"tls": {"host": "a.com", "issuer": "R3", "not_after": "` + notAfter + `", "protocol": "` + proto + `"}}`
	}
	expect(t, run(t, sslCheck, tls("2026-11-20T00:00:00.5Z", "TLS 1.3"), ""), "HTTPS certificate expired 10 day(s) ago")
	expect(t, run(t, sslCheck, tls("2026-12-08T12:00:00Z", "TLS 1.3"), ""), "HTTPS certificate expires in 7 day(s)")
	expect(t, run(t, sslCheck, tls("2026-12-25T00:00:00Z", "TLS 1.2"), ""), "expires in 24 day(s)")
	expect(t, run(t, sslCheck, tls("2027-06-01T00:00:00Z", "TLS 1.0"), ""), "outdated TLS version (TLS 1.0)")
	if got := run(t, sslCheck, tls("2027-06-01T00:00:00Z", "TLS 1.3"), ""); got != "" {
		t.Errorf("healthy certificate: %q", got)
	}
	expect(t, run(t, sslCheck, `{"tls": {"host": "a.com", "error": "x509: certificate is valid for b.com"}}`, ""), "HTTPS certificate is not valid")
	if got := run(t, sslCheck, `{"url": "https://a.com/about"}`, ""); got != "" {
		t.Errorf("no tls field: %q", got)
	}
}

func TestRobotsCheck(t *testing.T) {
	got := run(t, robotsCheck, `{"url": "http://s/robots.txt", "status": 200, "bytes": 300, "crawl_delay": 30,
		"unknown": ["line 3: Dissallow: /drafts/"], "orphans": ["line 1: Disallow: /tmp/"],
		"blocked_assets": ["http://s/assets/site.css"], "blocks_googlebot": true}`, "")
	expect(t, got, "robots.txt blocks Googlebot from the whole site", "blocks 1 stylesheet(s) or script(s)",
		"1 line(s) crawlers ignore", "1 rule(s) outside any User-agent group", "does not name the sitemap", "wait 30 s")
	if got := run(t, robotsCheck, `{"url": "http://s/robots.txt", "status": 200, "sitemaps": ["http://s/sitemap.xml"]}`, ""); got != "" {
		t.Errorf("clean robots.txt: %q", got)
	}
	if got := run(t, robotsCheck, `{"url": "http://s/robots.txt", "status": 404}`, ""); got != "" {
		t.Errorf("no robots.txt is fine: %q", got)
	}
}
