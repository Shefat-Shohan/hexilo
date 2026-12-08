// Package api serves the engine's HTTP endpoints: missions, runs, findings,
// fixes and their approval, reports, and the live event stream.
package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hexilo/engine/mission"
	"hexilo/engine/report"
	"hexilo/engine/store"
	"hexilo/engine/swarm"
)

// Pinger reports whether a dependency (the database) is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Swarm is what the API needs from the engine.
type Swarm interface {
	StartRun(ctx context.Context, req swarm.RunRequest) (int64, error)
	MissionList() []*mission.Mission
	Report(ctx context.Context, runID int64) (*report.Report, error)
}

// Runs is what the API needs from the store.
type Runs interface {
	GetRun(ctx context.Context, id int64) (*store.Run, error)
	ListRuns(ctx context.Context, limit int) ([]store.Run, error)
	RunSummary(ctx context.Context, runID int64) (*store.Summary, error)
	ListFindings(ctx context.Context, runID int64, state string) ([]store.Finding, error)
	ListCells(ctx context.Context, runID int64) ([]store.Cell, error)
	CellFindingCounts(ctx context.Context, runID int64) (map[int64]map[string]int, error)
	ListCellFindings(ctx context.Context, runID, cellID int64) ([]store.Finding, error)
	RecentLog(ctx context.Context, runID int64, limit int) ([]store.LogLine, error)
	ListFixes(ctx context.Context, runID, cellID int64) ([]store.Fix, error)
	GetFix(ctx context.Context, id int64) (*store.Fix, error)
	CellCosts(ctx context.Context, runID int64) ([]store.CellCost, error)
}

// Server holds the engine's dependencies for HTTP handlers.
type Server struct {
	Version string
	DB      Pinger
	Started time.Time
	Swarm   Swarm
	Runs    Runs
	Events  Events // nil: no live stream
	Heal    Healer
	Brain   Brain // nil: no broadcast or chat endpoints
	Board   Board
	Files   Files // nil: no site or design downloads
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/missions", s.listMissions)
	mux.HandleFunc("POST /api/runs", s.startRun)
	mux.HandleFunc("GET /api/runs", s.listRuns)
	mux.HandleFunc("GET /api/runs/{id}", s.getRun)
	mux.HandleFunc("GET /api/runs/{id}/findings", s.listFindings)
	mux.HandleFunc("GET /api/runs/{id}/cells", s.listCells)
	mux.HandleFunc("GET /api/runs/{id}/costs", s.listCosts)
	mux.HandleFunc("GET /api/runs/{id}/report", s.getReport)
	mux.HandleFunc("GET /api/runs/{id}/events", s.runEvents)
	mux.HandleFunc("GET /api/runs/{id}/report.html", s.getReportHTML)
	mux.HandleFunc("GET /api/runs/{id}/fixes", s.listFixes)
	mux.HandleFunc("POST /api/runs/{id}/fixes/approve-all", s.approveAll)
	mux.HandleFunc("POST /api/fixes/{id}/approve", s.approveFix)
	mux.HandleFunc("POST /api/fixes/{id}/decline", s.declineFix)
	mux.HandleFunc("POST /api/fixes/{id}/recheck", s.recheckFix)
	s.brainRoutes(mux)
	s.siteRoutes(mux)
	return mux
}

type statusResponse struct {
	Status   string `json:"status"`
	Version  string `json:"version"`
	Database string `json:"database"`
	Uptime   string `json:"uptime"`
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	resp := statusResponse{Status: "ok", Version: s.Version, Database: "ok", Uptime: time.Since(s.Started).Round(time.Second).String()}
	code := http.StatusOK

	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if s.DB == nil {
		resp.Database, resp.Status, code = "not configured", "degraded", http.StatusServiceUnavailable
	} else if err := s.DB.Ping(ctx); err != nil {
		resp.Database, resp.Status, code = "unreachable", "degraded", http.StatusServiceUnavailable
	}
	writeJSON(w, code, resp)
}

type missionView struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Source      string   `json:"source"`
	Cell        string   `json:"cell"`
	Cells       int      `json:"cells"`
	URL         string   `json:"url,omitempty"`   // website missions: default start URL
	Repo        string   `json:"repo,omitempty"`  // repo missions: default repository folder
	Test        string   `json:"test,omitempty"`  // repo missions: the command that proves code fixes
	Image       string   `json:"image,omitempty"` // image missions: the default design
	MatchTarget float64  `json:"match_target,omitempty"`
	MaxRounds   int      `json:"max_rounds,omitempty"`
	Skills      []string `json:"skills"`
	Bees        int      `json:"bees"`
	BudgetUSD   float64  `json:"budget_usd"`
	VerifyMode  string   `json:"verify_mode"`
}

func (s *Server) listMissions(w http.ResponseWriter, _ *http.Request) {
	out := []missionView{}
	for _, m := range s.Swarm.MissionList() {
		out = append(out, missionView{
			Name: m.Name, Description: m.Description, Source: m.Source.Type, Cell: m.Cell,
			Cells: len(m.Source.Cells), URL: m.Source.URL, Repo: m.Source.Path, Test: m.Source.Test, Image: m.Source.Image, MatchTarget: m.Source.MatchTarget, MaxRounds: m.Source.MaxRounds, Skills: m.Skills, Bees: m.Bees, BudgetUSD: m.Budget.MaxUSD, VerifyMode: m.Verify.Mode,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type startRunRequest struct {
	Mission   string   `json:"mission"`
	BudgetUSD *float64 `json:"budget_usd,omitempty"`
	URL       string   `json:"url,omitempty"`  // website missions: start URL
	Repo      string   `json:"repo,omitempty"` // repo missions: repository folder under SWARM_REPO_ROOTS
	// Image missions: a design path under the roots, or the design itself
	// (base64 PNG or JPEG), and what the page is for.
	Image        string `json:"image,omitempty"`
	ImageBase64  string `json:"image_base64,omitempty"`
	Instructions string `json:"instructions,omitempty"`
}

func (s *Server) startRun(w http.ResponseWriter, r *http.Request) {
	var req startRunRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 17<<20)) // a design image fits
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	var image []byte
	if req.ImageBase64 != "" {
		b64 := req.ImageBase64
		if i := strings.Index(b64, ";base64,"); i >= 0 && strings.HasPrefix(b64, "data:") {
			b64 = b64[i+8:]
		}
		var err error
		if image, err = base64.StdEncoding.DecodeString(b64); err != nil {
			writeError(w, http.StatusBadRequest, "image_base64 is not base64")
			return
		}
	}
	if req.Mission == "" {
		writeError(w, http.StatusBadRequest, "mission is required")
		return
	}
	budget := -1.0 // mission default
	if req.BudgetUSD != nil {
		if *req.BudgetUSD < 0 {
			writeError(w, http.StatusBadRequest, "budget_usd must be >= 0")
			return
		}
		budget = *req.BudgetUSD
	}
	id, err := s.Swarm.StartRun(r.Context(), swarm.RunRequest{Mission: req.Mission, BudgetUSD: budget, URL: req.URL, Repo: req.Repo,
		Image: req.Image, ImageData: image, Instructions: req.Instructions})
	if errors.Is(err, swarm.ErrUnknownMission) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if errors.Is(err, swarm.ErrInvalidRun) {
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), swarm.ErrInvalidRun.Error()+": "))
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "state": store.RunQueued})
}

func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.Runs.ListRuns(r.Context(), 50)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) getRun(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	run, err := s.Runs.GetRun(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}
	sum, err := s.Runs.RunSummary(r.Context(), id)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "summary": sum})
}

var findingStates = map[string]bool{"": true, "suspected": true, "confirmed": true, "rejected": true, "merged": true}

func (s *Server) listFindings(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	if raw := r.URL.Query().Get("cell"); raw != "" {
		cellID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || cellID < 1 {
			writeError(w, http.StatusBadRequest, "invalid cell id")
			return
		}
		out, err := s.Runs.ListCellFindings(r.Context(), id, cellID)
		if err != nil {
			s.internal(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	state := r.URL.Query().Get("state")
	if !findingStates[state] {
		writeError(w, http.StatusBadRequest, "state must be suspected, confirmed, rejected or merged")
		return
	}
	out, err := s.Runs.ListFindings(r.Context(), id, state)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listCells(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	out, err := s.Runs.ListCells(r.Context(), id)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getReport(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	out, err := s.Swarm.Report(r.Context(), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "run not found")
	case errors.Is(err, swarm.ErrNotReady):
		writeError(w, http.StatusConflict, "run has not completed")
	case err != nil:
		s.internal(w, err)
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

func runID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid run id")
		return 0, false
	}
	return id, true
}

// internal logs the real error and returns a generic message: error details
// stay out of responses.
func (s *Server) internal(w http.ResponseWriter, err error) {
	slog.Error("api error", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// listCosts returns LLM spend per page (cell) for a run, most expensive first.
func (s *Server) listCosts(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	out, err := s.Runs.CellCosts(r.Context(), id)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
