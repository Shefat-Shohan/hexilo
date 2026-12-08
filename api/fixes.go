package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"hexilo/engine/heal"
	"hexilo/engine/report"
	"hexilo/engine/store"
	"hexilo/engine/swarm"
)

// Healer is what the approval endpoints need from the engine.
type Healer interface {
	ApproveFix(ctx context.Context, id int64, after *string) (*store.Fix, error)
	DeclineFix(ctx context.Context, id int64) (*store.Fix, error)
	RecheckFix(ctx context.Context, id int64) (*store.Fix, error)
	ApproveAll(ctx context.Context, runID int64) (int, error)
}

// maxAfterBytes caps an edited fix.
const maxAfterBytes = 256 << 10

func (s *Server) listFixes(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	var cellID int64
	if raw := r.URL.Query().Get("cell"); raw != "" {
		var err error
		if cellID, err = strconv.ParseInt(raw, 10, 64); err != nil || cellID < 1 {
			writeError(w, http.StatusBadRequest, "invalid cell id")
			return
		}
	}
	out, err := s.Runs.ListFixes(r.Context(), id, cellID)
	if err != nil {
		s.internal(w, err)
		return
	}
	if out == nil {
		out = []store.Fix{}
	}
	writeJSON(w, http.StatusOK, out)
}

func fixID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid fix id")
		return 0, false
	}
	return id, true
}

type approveRequest struct {
	After *string `json:"after,omitempty"` // edited change; omit to approve as prepared
}

func (s *Server) approveFix(w http.ResponseWriter, r *http.Request) {
	id, ok := fixID(w, r)
	if !ok {
		return
	}
	var req approveRequest
	if r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, maxAfterBytes+1024)
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
	}
	if req.After != nil && len(*req.After) > maxAfterBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "the edited fix is too large")
		return
	}
	f, err := s.Heal.ApproveFix(r.Context(), id, req.After)
	s.fixResult(w, f, err)
}

func (s *Server) declineFix(w http.ResponseWriter, r *http.Request) {
	id, ok := fixID(w, r)
	if !ok {
		return
	}
	f, err := s.Heal.DeclineFix(r.Context(), id)
	s.fixResult(w, f, err)
}

func (s *Server) recheckFix(w http.ResponseWriter, r *http.Request) {
	id, ok := fixID(w, r)
	if !ok {
		return
	}
	f, err := s.Heal.RecheckFix(r.Context(), id)
	s.fixResult(w, f, err)
}

func (s *Server) approveAll(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	n, err := s.Heal.ApproveAll(r.Context(), id)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"approved": n})
}

// getReportHTML serves the report as a standalone page; ?download=1 saves it.
func (s *Server) getReportHTML(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	rep, err := s.Swarm.Report(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "run not found")
		return
	case errors.Is(err, swarm.ErrNotReady):
		writeError(w, http.StatusConflict, "run has not completed")
		return
	case err != nil:
		s.internal(w, err)
		return
	}
	var buf bytes.Buffer
	if err := report.WriteHTML(&buf, rep); err != nil {
		s.internal(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// The page has no scripts; keep it that way even if a finding's text
	// looks like markup (the template escapes it, this is a second lock).
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	if r.URL.Query().Get("download") == "1" {
		h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="swarm-run-%d-report.html"`, id))
	}
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) fixResult(w http.ResponseWriter, f *store.Fix, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "fix not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "this fix was already decided or is being applied; reload to see its state")
	case errors.Is(err, heal.ErrNeedsInput):
		writeError(w, http.StatusBadRequest, "write the text for this fix before approving it")
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, f)
	}
}

// getPackFile downloads a file of a fix pack (an optimised image, a
// corrected robots.txt or sitemap). Only names the pack lists are served.
func (s *Server) getPackFile(w http.ResponseWriter, r *http.Request) {
	id, ok := fixID(w, r)
	if !ok {
		return
	}
	f, err := s.Runs.GetFix(r.Context(), id)
	if err != nil || len(f.Pack) == 0 {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var pack struct {
		Files []struct {
			Name string `json:"name"`
		} `json:"files"`
	}
	name := r.PathValue("name")
	listed := false
	if json.Unmarshal(f.Pack, &pack) == nil {
		for _, x := range pack.Files {
			listed = listed || x.Name == name
		}
	}
	if !listed {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	s.serveKey(w, r, swarm.PackKey(f.RunID, f.FindingID, name), name)
}
