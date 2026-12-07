package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeDB struct{ err error }

func (f fakeDB) Ping(context.Context) error { return f.err }

func TestStatus(t *testing.T) {
	cases := []struct {
		name     string
		db       Pinger
		wantCode int
		wantDB   string
	}{
		{"healthy", fakeDB{}, http.StatusOK, "ok"},
		{"db down", fakeDB{errors.New("boom")}, http.StatusServiceUnavailable, "unreachable"},
		{"no db", nil, http.StatusServiceUnavailable, "not configured"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{Version: "test", DB: tc.db, Started: time.Now()}
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/api/status", nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("code = %d, want %d", rec.Code, tc.wantCode)
			}
			var body statusResponse
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body.Database != tc.wantDB {
				t.Fatalf("database = %q, want %q", body.Database, tc.wantDB)
			}
		})
	}
}

func TestHealthz(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
}
