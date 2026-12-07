package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"hexilo/engine/events"
	"hexilo/engine/store"
)

// Events is what the live stream needs from the event hub.
type Events interface {
	Subscribe(runID int64) (<-chan events.Event, func())
}

// cellView is one hive-map cell in a snapshot.
type cellView struct {
	ID        int64   `json:"id"`
	Key       string  `json:"key"`
	State     string  `json:"state"`
	Demand    float64 `json:"demand"`
	Bee       *string `json:"bee"`
	Suspected int     `json:"suspected"`
	Confirmed int     `json:"confirmed"`
	Rejected  int     `json:"rejected"`
	Merged    int     `json:"merged"`
	Error     *string `json:"error,omitempty"`
	// Image runs: how close the section is to the design, and its round.
	Score *float64 `json:"score,omitempty"`
	Round *float64 `json:"round,omitempty"`
}

type snapshot struct {
	Run     *store.Run      `json:"run"`
	Summary *store.Summary  `json:"summary"`
	Cells   []cellView      `json:"cells"`
	Log     []store.LogLine `json:"log"`
}

// snapshotLog is how many recent log lines a snapshot carries.
const snapshotLog = 200

func (s *Server) snapshot(r *http.Request, id int64) (*snapshot, error) {
	ctx := r.Context()
	run, err := s.Runs.GetRun(ctx, id)
	if err != nil {
		return nil, err
	}
	sum, err := s.Runs.RunSummary(ctx, id)
	if err != nil {
		return nil, err
	}
	cells, err := s.Runs.ListCells(ctx, id)
	if err != nil {
		return nil, err
	}
	counts, err := s.Runs.CellFindingCounts(ctx, id)
	if err != nil {
		return nil, err
	}
	log, err := s.Runs.RecentLog(ctx, id, snapshotLog)
	if err != nil {
		return nil, err
	}
	out := &snapshot{Run: run, Summary: sum, Cells: make([]cellView, len(cells)), Log: log}
	for i, c := range cells {
		n := counts[c.ID]
		out.Cells[i] = cellView{ID: c.ID, Key: c.Key, State: c.State, Demand: c.Demand, Bee: c.ClaimedBy,
			Suspected: n["suspected"], Confirmed: n["confirmed"], Rejected: n["rejected"], Merged: n["merged"], Error: c.Error}
		if v, ok := c.Context["score"].(float64); ok {
			out.Cells[i].Score = &v
		}
		if v, ok := c.Context["round"].(float64); ok && c.Type == "section" {
			out.Cells[i].Round = &v
		}
	}
	return out, nil
}

// runEvents streams a run as Server-Sent Events: first a "snapshot" of the
// whole run (with its recent log), then small "run", "cell", "cells" and "log" updates. If the
// stream ends (engine restart, slow client) the browser reconnects and gets
// a fresh snapshot, so nothing is lost.
func (s *Server) runEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok || s.Events == nil {
		writeError(w, http.StatusNotImplemented, "live updates are not available")
		return
	}
	// Subscribe before reading the snapshot, so no update falls in between.
	ch, cancel := s.Events.Subscribe(id)
	defer cancel()
	snap, err := s.snapshot(r, id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	if err != nil {
		s.internal(w, err)
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // nginx: don't buffer the stream
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 3000\n\n")
	if err := writeEvent(w, "snapshot", snap); err != nil {
		return
	}
	flusher.Flush()

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			// Keeps proxies from closing an idle stream.
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		case ev, open := <-ch:
			if !open {
				return // dropped (too slow or listener restarted): the browser reconnects
			}
			if err := writeEvent(w, ev.Type, ev); err != nil {
				return
			}
		}
		flusher.Flush()
	}
}

func writeEvent(w http.ResponseWriter, name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	// JSON has no raw newlines, so one data line is enough.
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, strings.ReplaceAll(string(b), "\n", ""))
	return err
}
