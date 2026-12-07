package website

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/temoto/robotstxt"
)

// TLSInfo is the certificate the crawled host presented (HTTPS sites only).
type TLSInfo struct {
	Host      string    `json:"host"`
	Subject   string    `json:"subject"`
	Issuer    string    `json:"issuer"`
	NotAfter  time.Time `json:"not_after"`
	DNSNames  []string  `json:"dns_names,omitempty"`
	Protocol  string    `json:"protocol"`        // TLS 1.2, TLS 1.3
	Error     string    `json:"error,omitempty"` // the certificate was refused (expired, wrong name, untrusted)
	CheckedAt time.Time `json:"checked_at"`
}

// noteTLS records the crawled host's certificate from the first HTTPS answer.
func (c *crawler) noteTLS(u *url.URL, res *http.Response) {
	if c.tls != nil || u.Host != c.host || res.TLS == nil || len(res.TLS.PeerCertificates) == 0 {
		return
	}
	cert := res.TLS.PeerCertificates[0]
	c.tls = &TLSInfo{
		Host: u.Hostname(), Subject: cert.Subject.CommonName, Issuer: cert.Issuer.CommonName,
		NotAfter: cert.NotAfter, DNSNames: cert.DNSNames, Protocol: tlsVersion(res.TLS.Version), CheckedAt: time.Now(),
	}
	if c.tls.Issuer == "" && len(cert.Issuer.Organization) > 0 {
		c.tls.Issuer = cert.Issuer.Organization[0]
	}
}

// noteTLSError records a certificate the HTTP client refused on the crawled host.
func (c *crawler) noteTLSError(u *url.URL, err error) {
	if c.tls != nil || u.Host != c.host || u.Scheme != "https" {
		return
	}
	var (
		invalid  x509.CertificateInvalidError
		hostname x509.HostnameError
		unknown  x509.UnknownAuthorityError
		verify   *tls.CertificateVerificationError
	)
	switch {
	case errors.As(err, &invalid), errors.As(err, &hostname), errors.As(err, &unknown), errors.As(err, &verify):
		c.tls = &TLSInfo{Host: u.Hostname(), Error: shortErr(err), CheckedAt: time.Now()}
	}
}

func tlsVersion(v uint16) string {
	switch v {
	case 0x0304:
		return "TLS 1.3"
	case 0x0303:
		return "TLS 1.2"
	case 0x0302:
		return "TLS 1.1"
	case 0x0301:
		return "TLS 1.0"
	}
	return "unknown"
}

// Robots is what the crawl learned about robots.txt.
type Robots struct {
	URL        string   `json:"url"`
	Status     int      `json:"status"`
	Bytes      int      `json:"bytes"`
	Sitemaps   []string `json:"sitemaps,omitempty"` // Sitemap: lines
	CrawlDelay float64  `json:"crawl_delay,omitempty"`
	// Lines a crawler will ignore: an unknown directive (often a typo such
	// as "Dissalow") or no "field: value" shape.
	Unknown []string `json:"unknown,omitempty"`
	// Rules before any User-agent line belong to no group and are ignored.
	Orphans []string `json:"orphans,omitempty"`
	// The whole site is closed to all crawlers, or to Googlebot.
	BlocksAll       bool `json:"blocks_all"`
	BlocksGooglebot bool `json:"blocks_googlebot"`
	// Stylesheets and scripts used by crawled pages that Googlebot may not
	// fetch, so Google cannot render the pages as visitors see them.
	BlockedAssets []string `json:"blocked_assets,omitempty"`
	Body          []byte   `json:"-"`

	google *robotstxt.Group
}

// knownRobotsFields are the directives crawlers act on, plus widely used
// non-standard ones that are harmless.
var knownRobotsFields = map[string]bool{
	"user-agent": true, "allow": true, "disallow": true, "sitemap": true, "crawl-delay": true,
	"host": true, "clean-param": true, "request-rate": true, "visit-time": true, "noindex": true,
}

// maxRobotsNotes caps the lines quoted per kind of problem.
const maxRobotsNotes = 20

func newRobots(u string, status int, body []byte, data *robotstxt.RobotsData) *Robots {
	r := &Robots{URL: u, Status: status, Bytes: len(body), Body: body}
	if status != http.StatusOK {
		return r
	}
	r.Sitemaps = data.Sitemaps
	if g := data.FindGroup("*"); g != nil {
		r.CrawlDelay = g.CrawlDelay.Seconds()
		r.BlocksAll = !g.Test("/")
	}
	r.google = data.FindGroup("Googlebot")
	r.BlocksGooglebot = r.google != nil && !r.google.Test("/")

	inGroup := false
	for i, line := range strings.Split(string(body), "\n") {
		text := strings.TrimSpace(line)
		if j := strings.IndexByte(text, '#'); j >= 0 {
			text = strings.TrimSpace(text[:j])
		}
		if text == "" {
			continue
		}
		note := func(list *[]string) {
			if len(*list) < maxRobotsNotes {
				*list = append(*list, "line "+itoa(i+1)+": "+text)
			}
		}
		field, _, ok := strings.Cut(text, ":")
		field = strings.ToLower(strings.TrimSpace(field))
		switch {
		case !ok || !knownRobotsFields[field]:
			note(&r.Unknown)
		case field == "user-agent":
			inGroup = true
		case (field == "allow" || field == "disallow" || field == "crawl-delay") && !inGroup:
			note(&r.Orphans)
		}
	}
	return r
}

// checkAssets lists the stylesheets and scripts of crawled pages, on the
// crawled host, that Googlebot may not fetch.
func (r *Robots) checkAssets(pages []*Page, host string) {
	if r == nil || r.google == nil {
		return
	}
	seen := map[string]bool{}
	for _, p := range pages {
		for _, a := range p.Assets {
			u, err := url.Parse(a)
			if err != nil || u.Host != host || seen[a] {
				continue
			}
			seen[a] = true
			path := u.EscapedPath()
			if u.RawQuery != "" {
				path += "?" + u.RawQuery
			}
			if !r.google.Test(path) {
				r.BlockedAssets = append(r.BlockedAssets, a)
			}
		}
	}
	sort.Strings(r.BlockedAssets)
	if len(r.BlockedAssets) > maxRobotsNotes {
		r.BlockedAssets = r.BlockedAssets[:maxRobotsNotes]
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// ErrBadCertificate: the site's HTTPS certificate was refused (expired,
// issued for another name, or not trusted), so nothing can be crawled.
var ErrBadCertificate = errors.New("website: the site's HTTPS certificate is not valid")

// withoutOrphanRules drops Allow, Disallow and Crawl-delay lines that come
// before the first User-agent line.
func withoutOrphanRules(body []byte) []byte {
	lines := strings.Split(string(body), "\n")
	out := make([]string, 0, len(lines))
	inGroup := false
	for _, line := range lines {
		field, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch strings.ToLower(strings.TrimSpace(field)) {
		case "user-agent":
			inGroup = true
		case "allow", "disallow", "crawl-delay":
			if !inGroup {
				continue
			}
		}
		out = append(out, line)
	}
	return []byte(strings.Join(out, "\n"))
}
