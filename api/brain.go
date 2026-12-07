package api

// The swarm's brain over HTTP: the queen's broadcast (read, change, send a
// chat proposal), escalations, and the chat with the queen.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"hexilo/engine/broadcast"
	"hexilo/engine/store"
	"hexilo/engine/swarm"
)

// Brain is what the broadcast and chat endpoints need from the engine.
type Brain interface {
	Chat(ctx context.Context, runID int64, text string, cellID int64) (*store.ChatMessage, *store.ChatMessage, error)
	Rebroadcast(ctx context.Context, runID int64, c broadcast.Change) (int, error)
	SendProposal(ctx context.Context, runID, messageID int64) (int, error)
}

// Board is what they read from the store.
type Board interface {
	ListBroadcasts(ctx context.Context, runID int64) ([]store.BroadcastRow, error)
	ListEscalations(ctx context.Context, runID, cellID int64) ([]store.EscalationRow, error)
	ListChat(ctx context.Context, runID int64, limit int) ([]store.ChatMessage, error)
}

func (s *Server) brainRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/runs/{id}/broadcasts", s.listBroadcasts)
	mux.HandleFunc("POST /api/runs/{id}/broadcasts", s.rebroadcast)
	mux.HandleFunc("GET /api/runs/{id}/escalations", s.listEscalations)
	mux.HandleFunc("GET /api/runs/{id}/chat", s.listChat)
	mux.HandleFunc("POST /api/runs/{id}/chat", s.chat)
}

func (s *Server) brainReady(w http.ResponseWriter) bool {
	if s.Brain == nil || s.Board == nil {
		writeError(w, http.StatusServiceUnavailable, "the queen is not available on this engine")
		return false
	}
	return true
}

func (s *Server) listBroadcasts(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok || !s.brainReady(w) {
		return
	}
	out, err := s.Board.ListBroadcasts(r.Context(), id)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type rebroadcastRequest struct {
	Change        *broadcast.Change `json:"change,omitempty"`
	ChatMessageID int64             `json:"chat_message_id,omitempty"`
}

func (s *Server) rebroadcast(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok || !s.brainReady(w) {
		return
	}
	var req rebroadcastRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	var v int
	var err error
	switch {
	case (req.Change == nil) == (req.ChatMessageID == 0):
		writeError(w, http.StatusBadRequest, "give either change or chat_message_id")
		return
	case req.Change != nil:
		v, err = s.Brain.Rebroadcast(r.Context(), id, *req.Change)
	default:
		v, err = s.Brain.SendProposal(r.Context(), id, req.ChatMessageID)
	}
	if s.brainError(w, err) {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"version": v})
}

func (s *Server) listEscalations(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok || !s.brainReady(w) {
		return
	}
	var cellID int64
	if raw := r.URL.Query().Get("cell"); raw != "" {
		c, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || c < 1 {
			writeError(w, http.StatusBadRequest, "invalid cell id")
			return
		}
		cellID = c
	}
	out, err := s.Board.ListEscalations(r.Context(), id, cellID)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listChat(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok || !s.brainReady(w) {
		return
	}
	out, err := s.Board.ListChat(r.Context(), id, 200)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type chatRequest struct {
	Text   string `json:"text"`
	CellID int64  `json:"cell_id,omitempty"`
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	id, ok := runID(w, r)
	if !ok || !s.brainReady(w) {
		return
	}
	var req chatRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	q, a, err := s.Brain.Chat(r.Context(), id, req.Text, req.CellID)
	if s.brainError(w, err) {
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"question": q, "answer": a})
}

// brainError writes the response for err and reports whether there was one.
func (s *Server) brainError(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, swarm.ErrInvalidRun):
		writeError(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), swarm.ErrInvalidRun.Error()+": "))
	case errors.Is(err, swarm.ErrRunOver):
		writeError(w, http.StatusConflict, "the run is over; a new broadcast would change nothing")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "that proposal was already sent to the swarm")
	case errors.Is(err, swarm.ErrNoQueen):
		writeError(w, http.StatusServiceUnavailable, "the queen has no model configured, so she cannot chat")
	default:
		s.internal(w, err)
	}
	return true
}
