package api

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

type memFiles map[string]string

func (m memFiles) Get(_ context.Context, key string) (io.ReadCloser, error) {
	v, ok := m[key]
	if !ok {
		return nil, errors.New("missing")
	}
	return io.NopCloser(strings.NewReader(v)), nil
}

func (m memFiles) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out, nil
}

func TestSiteRoutes(t *testing.T) {
	files := memFiles{
		"site/run_3/index.html":           "<h1>Hi</h1>",
		"site/run_3/styles.css":           "h1{}",
		"site/run_3/assets/cup.png":       "png",
		"site/run_3/sections/01.html":     "work file",
		"design/run_3/source.png":         "src",
		"design/run_3/render_42.png":      "r",
		"design/run_3/render_42.best.png": "best",
		"secret.txt":                      "no",
	}
	h := (&Server{Files: files}).Handler()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	rec := get("/api/runs/3/site/index.html")
	if rec.Code != 200 || rec.Body.String() != "<h1>Hi</h1>" || !strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("index: %d %q %q", rec.Code, rec.Body.String(), rec.Header())
	}
	for _, p := range []string{"/api/runs/3/site/sections/01.html", "/api/runs/3/site/..%2F..%2Fsecret.txt", "/api/runs/3/design/render_42.best.png",
		"/api/runs/3/design/..%2Fsecret.txt", "/api/runs/4/site/index.html"} {
		if rec := get(p); rec.Code != 404 {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}
	if rec := get("/api/runs/3/design/render_42.png"); rec.Code != 200 || rec.Body.String() != "r" {
		t.Fatalf("render: %d", rec.Code)
	}
	rec = get("/api/runs/3/site.zip")
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if strings.Join(names, ",") != "assets/cup.png,index.html,styles.css" {
		t.Fatalf("zip: %v", names)
	}
	if rec := get("/api/runs/9/site.zip"); rec.Code != 404 {
		t.Fatalf("zip without a site: %d", rec.Code)
	}
}

func TestPackFile(t *testing.T) {
	files := memFiles{"fixpacks/run_3/finding_9/robots.txt": "User-agent: *\n", "fixpacks/run_3/finding_9/other.txt": "x"}
	h := (&Server{Files: files, Runs: fakeRuns{}}).Handler()
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	rec := get("/api/fixes/7/files/robots.txt")
	if rec.Code != 200 || rec.Body.String() != "User-agent: *\n" || !strings.Contains(rec.Header().Get("Content-Disposition"), `filename="robots.txt"`) {
		t.Fatalf("file: %d %q %q", rec.Code, rec.Body.String(), rec.Header())
	}
	for _, p := range []string{"/api/fixes/7/files/other.txt", "/api/fixes/8/files/robots.txt", "/api/fixes/7/files/..%2Frobots.txt"} {
		if rec := get(p); rec.Code != 404 {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}
}
