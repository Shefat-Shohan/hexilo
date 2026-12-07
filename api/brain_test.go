package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hexilo/engine/broadcast"
	"hexilo/engine/store"
	"hexilo/engine/swarm"
)

type fakeBrain struct {
	change *broadcast.Change
	sent   int64
}

func (b *fakeBrain) Chat(_ context.Context, runID int64, text string, cellID int64) (*store.ChatMessage, *store.ChatMessage, error) {
	if text == "" {
		return nil, nil, swarm.ErrInvalidRun
	}
	if runID == 9 {
		return nil, nil, swarm.ErrNoQueen
	}
	return &store.ChatMessage{ID: 1, Role: "person", Text: text}, &store.ChatMessage{ID: 2, Role: "queen", Text: "ok"}, nil
}

func (b *fakeBrain) Rebroadcast(_ context.Context, runID int64, c broadcast.Change) (int, error) {
	if runID == 8 {
		return 0, swarm.ErrRunOver
	}
	b.change = &c
	return 2, nil
}

func (b *fakeBrain) SendProposal(_ context.Context, _ int64, id int64) (int, error) {
	if id == 99 {
		return 0, store.ErrConflict
	}
	b.sent = id
	return 3, nil
}

type fakeBoard struct{}

func (fakeBoard) ListBroadcasts(context.Context, int64) ([]store.BroadcastRow, error) {
	return []store.BroadcastRow{{Broadcast: broadcast.Broadcast{Version: 1, Goal: "g"}, Author: "mission"}}, nil
}
func (fakeBoard) ListEscalations(_ context.Context, _ int64, cellID int64) ([]store.EscalationRow, error) {
	return []store.EscalationRow{{ID: 1, CellID: cellID}}, nil
}
func (fakeBoard) ListChat(context.Context, int64, int) ([]store.ChatMessage, error) {
	return []store.ChatMessage{}, nil
}

func TestBrainEndpoints(t *testing.T) {
	b := &fakeBrain{}
	h := (&Server{Brain: b, Board: fakeBoard{}}).Handler()
	do := func(method, path, body string) (int, string) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	cases := []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"GET", "/api/runs/1/broadcasts", "", 200, `"goal":"g"`},
		{"POST", "/api/runs/1/broadcasts", `{"change":{"language":"bn","reason":"r"}}`, 201, `"version":2`},
		{"POST", "/api/runs/1/broadcasts", `{"chat_message_id":5}`, 201, `"version":3`},
		{"POST", "/api/runs/1/broadcasts", `{"chat_message_id":99}`, 409, "already sent"},
		{"POST", "/api/runs/8/broadcasts", `{"change":{"language":"bn","reason":"r"}}`, 409, "run is over"},
		{"POST", "/api/runs/1/broadcasts", `{}`, 400, "either"},
		{"POST", "/api/runs/1/broadcasts", `{"change":{"reason":"r"},"chat_message_id":5}`, 400, "either"},
		{"GET", "/api/runs/1/escalations?cell=4", "", 200, `"cell_id":4`},
		{"GET", "/api/runs/1/escalations?cell=x", "", 400, "invalid cell"},
		{"GET", "/api/runs/1/chat", "", 200, "[]"},
		{"POST", "/api/runs/1/chat", `{"text":"কী পাওয়া গেছে?"}`, 201, `"answer"`},
		{"POST", "/api/runs/1/chat", `{"text":""}`, 400, ""},
		{"POST", "/api/runs/9/chat", `{"text":"hi"}`, 503, "no model"},
		{"POST", "/api/runs/1/chat", `{"text":"hi","extra":1}`, 400, "invalid JSON"},
	}
	for _, c := range cases {
		code, body := do(c.method, c.path, c.body)
		if code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s %s %s: %d %s", c.method, c.path, c.body, code, body)
		}
	}
	if b.change == nil || b.change.Language != "bn" || b.sent != 5 {
		t.Fatalf("brain got change %+v, sent %d", b.change, b.sent)
	}

	// Without a brain the endpoints say so instead of panicking.
	rec := httptest.NewRecorder()
	(&Server{}).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/runs/1/chat", nil))
	var e map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &e)
	if rec.Code != http.StatusServiceUnavailable || e["error"] == "" {
		t.Fatalf("no brain: %d %v", rec.Code, e)
	}
}
