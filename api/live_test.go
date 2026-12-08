package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"hexilo/engine/events"
	"hexilo/engine/store"
)

type fakeRuns struct{}

func (fakeRuns) GetRun(_ context.Context, id int64) (*store.Run, error) {
	if id != 7 {
		return nil, store.ErrNotFound
	}
	return &store.Run{ID: 7, State: "scanning"}, nil
}
func (fakeRuns) ListRuns(context.Context, int) ([]store.Run, error) { return nil, nil }
func (fakeRuns) RunSummary(context.Context, int64) (*store.Summary, error) {
	return &store.Summary{}, nil
}
func (fakeRuns) ListFindings(context.Context, int64, string) ([]store.Finding, error) {
	return nil, nil
}
func (fakeRuns) ListCells(context.Context, int64) ([]store.Cell, error) {
	return []store.Cell{{ID: 1, Key: "https://s/", State: "pending"}}, nil
}
func (fakeRuns) CellFindingCounts(context.Context, int64) (map[int64]map[string]int, error) {
	return map[int64]map[string]int{1: {"suspected": 2}}, nil
}
func (fakeRuns) ListCellFindings(context.Context, int64, int64) ([]store.Finding, error) {
	return nil, nil
}
func (fakeRuns) ListFixes(context.Context, int64, int64) ([]store.Fix, error) { return nil, nil }
func (fakeRuns) GetFix(_ context.Context, id int64) (*store.Fix, error) {
	if id != 7 {
		return nil, store.ErrNotFound
	}
	return &store.Fix{ID: 7, RunID: 3, FindingID: 9, Pack: []byte(`{"files":[{"name":"robots.txt"}],"steps":[]}`)}, nil
}
func (fakeRuns) CellCosts(context.Context, int64) ([]store.CellCost, error) { return nil, nil }
func (fakeRuns) RecentLog(context.Context, int64, int) ([]store.LogLine, error) {
	return []store.LogLine{{ID: 3, Level: "info", Msg: "Hive mapped"}}, nil
}

func TestRunEventsStream(t *testing.T) {
	hub := events.NewHub()
	srv := httptest.NewServer((&Server{DB: fakeDB{}, Runs: fakeRuns{}, Events: hub}).Handler())
	defer srv.Close()

	if res, _ := http.Get(srv.URL + "/api/runs/99/events"); res.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown run: %d", res.StatusCode)
	}

	res, err := http.Get(srv.URL + "/api/runs/7/events")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	next := func(prefix string) string {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended waiting for %q", prefix)
				}
				if strings.HasPrefix(l, prefix) {
					return l
				}
			case <-deadline:
				t.Fatalf("no line starting %q", prefix)
			}
		}
	}
	next("event: snapshot")
	if d := next("data: "); !strings.Contains(d, `"suspected":2`) || !strings.Contains(d, `"state":"scanning"`) ||
		!strings.Contains(d, `"msg":"Hive mapped"`) {
		t.Fatalf("snapshot: %s", d)
	}
	// Events for other runs are not sent; this run's are.
	hub.Dispatch(events.Event{RunID: 8, Type: "log", Data: map[string]any{"msg": "other"}})
	hub.Dispatch(events.Event{RunID: 7, Type: "cell", Data: map[string]any{"id": 1, "state": "scanning"}})
	if l := next("event: "); l != "event: cell" {
		t.Fatalf("got %q", l)
	}
	if d := next("data: "); !strings.Contains(d, `"state":"scanning"`) {
		t.Fatalf("cell event: %s", d)
	}
}

func TestHubDropsSlowSubscriber(t *testing.T) {
	hub := events.NewHub()
	ch, cancel := hub.Subscribe(1)
	defer cancel()
	for i := 0; i < 300; i++ {
		hub.Dispatch(events.Event{RunID: 1, Type: "log"})
	}
	n := 0
	for range ch {
		n++
	}
	if n != 256 {
		t.Fatalf("delivered %d before closing, want 256", n)
	}
}
