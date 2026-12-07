package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hexilo/engine/heal"
	"hexilo/engine/store"
)

type fakeHealer struct{ gotAfter *string }

func (h *fakeHealer) ApproveFix(_ context.Context, id int64, after *string) (*store.Fix, error) {
	h.gotAfter = after
	switch id {
	case 1:
		return &store.Fix{ID: 1, State: store.FixApproved}, nil
	case 2:
		return nil, store.ErrConflict
	case 3:
		return nil, heal.ErrNeedsInput
	}
	return nil, store.ErrNotFound
}
func (h *fakeHealer) DeclineFix(context.Context, int64) (*store.Fix, error) {
	return &store.Fix{State: store.FixDeclined}, nil
}
func (h *fakeHealer) RecheckFix(context.Context, int64) (*store.Fix, error) {
	return nil, store.ErrConflict
}
func (h *fakeHealer) ApproveAll(context.Context, int64) (int, error) { return 3, nil }

func TestFixEndpoints(t *testing.T) {
	h := &fakeHealer{}
	srv := httptest.NewServer((&Server{DB: fakeDB{}, Runs: fakeRuns{}, Heal: h}).Handler())
	defer srv.Close()
	post := func(path, body string) (int, string) {
		res, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	cases := []struct {
		path, body string
		code       int
		has        string
	}{
		{"/api/fixes/1/approve", "", 200, `"state":"approved"`},
		{"/api/fixes/2/approve", "{}", 409, "already decided"},
		{"/api/fixes/3/approve", "{}", 400, "write the text"},
		{"/api/fixes/9/approve", "{}", 404, "not found"},
		{"/api/fixes/x/approve", "{}", 400, "invalid fix id"},
		{"/api/fixes/1/approve", "{not json", 400, "invalid JSON"},
		{"/api/fixes/1/decline", "", 200, `"state":"declined"`},
		{"/api/fixes/1/recheck", "", 409, "already decided"},
		{"/api/runs/4/fixes/approve-all", "", 200, `"approved":3`},
	}
	for _, c := range cases {
		code, body := post(c.path, c.body)
		if code != c.code || !strings.Contains(body, c.has) {
			t.Errorf("%s %q: %d %s", c.path, c.body, code, body)
		}
	}
	if code, _ := post("/api/fixes/1/approve", `{"after":"new text"}`); code != 200 || h.gotAfter == nil || *h.gotAfter != "new text" {
		t.Fatalf("edited approval: %d %v", code, h.gotAfter)
	}
}
