package swarm

import (
	"context"
	"strings"
	"testing"
	"time"

	"hexilo/engine/events"
	"hexilo/engine/queen"
)

// A run publishes what a live viewer needs: every state change, every cell
// moving to scanning and to its final state, and a closing log line.
func TestRunPublishesEvents(t *testing.T) {
	pool := testPool(t)
	hub := events.NewHub()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go hub.Run(ctx, pool)

	m := testMission(t, 8, "")
	e := startEngine(t, pool, m, &queen.Queen{})
	// Run ids restart at 1 after the schema reset.
	ch, unsub := hub.Subscribe(1)
	defer unsub()
	time.Sleep(300 * time.Millisecond) // let LISTEN start

	runID, err := e.StartRun(ctx, RunRequest{Mission: m.Name, BudgetUSD: -1})
	if err != nil || runID != 1 {
		t.Fatalf("run %d: %v", runID, err)
	}

	states := []string{}
	scanning, final := map[float64]bool{}, map[float64]string{}
	gotCells, gotDoneLog := false, false
	timeout := time.After(30 * time.Second)
	for !(gotDoneLog && len(states) > 0 && states[len(states)-1] == "completed") {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("stream closed")
			}
			switch ev.Type {
			case events.TypeRun:
				if s, ok := ev.Data["state"].(string); ok {
					states = append(states, s)
				}
			case events.TypeCells:
				gotCells = true
			case events.TypeCell:
				id := ev.Data["id"].(float64)
				switch ev.Data["state"] {
				case "scanning":
					scanning[id] = true
				case "issue", "clean", "error":
					final[id] = ev.Data["state"].(string)
				}
			case events.TypeLog:
				if msg, _ := ev.Data["msg"].(string); len(msg) > 12 && msg[:12] == "Run complete" {
					gotDoneLog = true
				}
			}
		case <-timeout:
			t.Fatalf("timed out; states %v, scanning %d, final %d, log %v", states, len(scanning), len(final), gotDoneLog)
		}
	}
	want := "mapping scanning verifying completed"
	if got := join(states); got != want {
		t.Fatalf("run states %q, want %q", got, want)
	}
	if !gotCells || len(scanning) != 8 || len(final) != 8 {
		t.Fatalf("cells event %v, scanning %d, final %d", gotCells, len(scanning), len(final))
	}
	// The log is stored too, so a viewer who connects late still sees it.
	lines, err := e.Store.RecentLog(ctx, runID, 200)
	if err != nil {
		t.Fatal(err)
	}
	var msgs []string
	for _, l := range lines {
		msgs = append(msgs, l.Msg)
	}
	all := strings.Join(msgs, "\n")
	for _, want := range []string{"Hive mapped", "Scan done", "Run complete"} {
		if !strings.Contains(all, want) {
			t.Fatalf("stored log lacks %q:\n%s", want, all)
		}
	}
}

func join(s []string) string {
	out := ""
	for i, v := range s {
		if i > 0 {
			out += " "
		}
		out += v
	}
	return out
}
