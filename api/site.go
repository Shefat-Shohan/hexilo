package api

// Image-to-website runs: the built site (for the preview frame and the zip
// download) and the design pictures (the source, each section's crop and
// render, the whole-page shot).

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
)

// Files reads the engine's stored files.
type Files interface {
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	List(ctx context.Context, prefix string) ([]string, error)
}

func (s *Server) siteRoutes(mux *http.ServeMux) {
	if s.Files == nil {
		return
	}
	mux.HandleFunc("GET /api/runs/{id}/site/{path...}", s.getSiteFile)
	mux.HandleFunc("GET /api/runs/{id}/design/{name}", s.getDesignFile)
	mux.HandleFunc("GET /api/runs/{id}/site.zip", s.getSiteZip)
	mux.HandleFunc("GET /api/fixes/{id}/files/{name}", s.getPackFile)
}

// cleanPath accepts a relative path inside the site, without "..".
func cleanPath(p string) (string, bool) {
	if p == "" {
		p = "index.html"
	}
	c := path.Clean("/" + p)[1:]
	if c == "" || c != p || strings.Contains(p, "..") || strings.ContainsAny(p, "\\\x00") {
		return "", false
	}
	return c, true
}

func (s *Server) getSiteFile(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(r.PathValue("path"))
	if !ok || strings.HasPrefix(p, "sections/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	// The page is model-written: it runs sandboxed, with no scripts and
	// nothing loaded from outside the site.
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'")
	s.serveKey(w, r, fmt.Sprintf("site/run_%d/%s", id, p), p)
}

var (
	designName = map[string]bool{"source.png": true, "shot.png": true, "design.json": true}
	designPart = regexp.MustCompile(`^(section_[0-9]{2}|render_[0-9]{1,18})\.png$`)
)

func (s *Server) getDesignFile(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !designName[name] && !designPart.MatchString(name) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	s.serveKey(w, r, fmt.Sprintf("design/run_%d/%s", id, name), name)
}

func (s *Server) serveKey(w http.ResponseWriter, r *http.Request, key, name string) {
	rc, err := s.Files.Get(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	defer rc.Close()
	ct := mime.TypeByExtension(path.Ext(name))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.Copy(w, rc)
}

// getSiteZip downloads the finished site: index.html, styles.css, tokens.css
// and the assets (not the per-section working files).
func (s *Server) getSiteZip(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	prefix := fmt.Sprintf("site/run_%d/", id)
	keys, err := s.Files.List(r.Context(), prefix)
	if err != nil {
		s.internal(w, err)
		return
	}
	var files []string
	hasIndex := false
	for _, k := range keys {
		p := strings.TrimPrefix(k, prefix)
		if strings.HasPrefix(p, "sections/") {
			continue
		}
		hasIndex = hasIndex || p == "index.html"
		files = append(files, p)
	}
	if !hasIndex {
		writeError(w, http.StatusNotFound, "the site is not built yet")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="site-run-%d.zip"`, id))
	zw := zip.NewWriter(w)
	for _, p := range files {
		if err := s.addZip(r.Context(), zw, prefix+p, p); err != nil {
			return // headers are sent; the client sees a broken download
		}
	}
	_ = zw.Close()
}

func (s *Server) addZip(ctx context.Context, zw *zip.Writer, key, name string) error {
	rc, err := s.Files.Get(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()
	f, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, rc)
	return err
}
