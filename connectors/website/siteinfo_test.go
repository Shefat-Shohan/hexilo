package website

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCrawlRecordsSiteFacts(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("Disallow: /tmp/\nUser-agent: *\nDissallow: /drafts/\nAllow: /\n\nUser-agent: Googlebot\nDisallow: /assets/\n"))
	})
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("X-Robots-Tag", "noindex")
		time.Sleep(30 * time.Millisecond)
		w.Write([]byte(`<html><head><link rel="stylesheet" href="/assets/site.css"><script src="/js/app.js"></script>
			<script src="https://cdn.example.invalid/x.js"></script></head><body>hi</body></html>`))
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()

	res, err := crawlTLS(t, srv)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Pages) != 1 {
		t.Fatalf("pages: %d", len(res.Pages))
	}
	p := res.Pages[0]
	if p.RobotsTag != "noindex" || p.TTFBMS < 25 || p.FetchMS < p.TTFBMS || len(p.Assets) != 3 {
		t.Errorf("page facts: tag %q ttfb %d fetch %d assets %v", p.RobotsTag, p.TTFBMS, p.FetchMS, p.Assets)
	}
	r := res.Robots
	if r == nil || r.Status != 200 || r.BlocksAll || r.BlocksGooglebot {
		t.Fatalf("robots: %+v", r)
	}
	if len(r.Unknown) != 1 || !strings.Contains(r.Unknown[0], "Dissallow") || len(r.Orphans) != 1 {
		t.Errorf("unknown %v orphans %v", r.Unknown, r.Orphans)
	}
	if len(r.BlockedAssets) != 1 || !strings.HasSuffix(r.BlockedAssets[0], "/assets/site.css") {
		t.Errorf("blocked assets: %v", r.BlockedAssets)
	}
	if res.TLS == nil || res.TLS.NotAfter.IsZero() || res.TLS.Protocol == "" || res.TLS.Error != "" {
		t.Errorf("tls: %+v", res.TLS)
	}
}

// A certificate the client does not trust stops the crawl with ErrBadCertificate.
func TestCrawlBadCertificate(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	_, err := Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 500})
	if err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("want a certificate error, got %v", err)
	}
	if !errors.Is(err, ErrBadCertificate) {
		t.Fatalf("not ErrBadCertificate: %v", err)
	}
}

// crawlTLS crawls an httptest TLS server, trusting its certificate.
func crawlTLS(t *testing.T, srv *httptest.Server) (*Result, error) {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	rootCAs = pool
	defer func() { rootCAs = nil }()
	return Crawl(context.Background(), Config{StartURL: srv.URL, AllowPrivate: true, RatePerSecond: 500, MaxPages: 1})
}
