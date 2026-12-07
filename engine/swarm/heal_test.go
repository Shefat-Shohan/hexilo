package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"hexilo/engine/heal"
	"hexilo/engine/queen"
	"hexilo/engine/store"
)

// A finding goes found → fix ready → approved → healed, proven by a re-check;
// policy applies a rules-made fix and a bandage on its own.
func TestHealingFlow(t *testing.T) {
	pool := testPool(t)
	m := testMission(t, 4, "heal:\n  fix: test\npolicy:\n  automatic: [remove repeated word, hide section]\n  ask_me: [write text]\n")
	e := startEngine(t, pool, m, &queen.Queen{})
	ctx := context.Background()

	runID, err := e.StartRun(ctx, RunRequest{Mission: m.Name, BudgetUSD: -1})
	if err != nil {
		t.Fatal(err)
	}
	if run := waitDone(t, e.Store, runID); run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, run.Error)
	}

	cells := map[string]store.Cell{}
	all, _ := e.Store.ListCells(ctx, runID)
	for _, c := range all {
		cells[c.Key] = c
	}
	fixes, err := e.Store.ListFixes(ctx, runID, 0)
	if err != nil {
		t.Fatal(err)
	}
	byAction := map[string]store.Fix{}
	for _, f := range fixes {
		byAction[f.CellKey+"/"+f.Action] = f
	}

	// c0 "the the problem": fixed by policy, re-checked, healed.
	rw := byAction["c0/"+heal.ActRemoveRepeatedWord]
	if rw.State != store.FixHealed || rw.Policy != heal.Automatic || rw.After != "the problem" {
		t.Fatalf("repeated word fix: %+v", rw)
	}
	var proof Proof
	if err := json.Unmarshal(rw.Proof, &proof); err != nil || !proof.Passed || proof.Skill != "double-words" {
		t.Fatalf("proof: %s (%v)", rw.Proof, err)
	}
	if cells["c0"].State != store.CellHealed || readText(t, e, cells["c0"].Ref) != "the problem" {
		t.Fatalf("c0: %+v", cells["c0"])
	}

	// c1 "": bandaged at once; the text has to come from a person.
	band, write := byAction["c1/"+heal.ActHideSection], byAction["c1/"+heal.ActWriteText]
	if band.State != store.FixApplied || write.State != store.FixProposed || write.Policy != heal.AskMe {
		t.Fatalf("c1 fixes: %+v / %+v", band, write)
	}
	if cells["c1"].State != store.CellFixReady || cells["c1"].Context["hidden"] != true {
		t.Fatalf("c1: %+v", cells["c1"])
	}
	if _, err := e.ApproveFix(ctx, write.ID, nil); !errors.Is(err, heal.ErrNeedsInput) {
		t.Fatalf("approve without text: %v", err)
	}
	text := "We are hiring bakers."
	if _, err := e.ApproveFix(ctx, write.ID, &text); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApproveFix(ctx, write.ID, &text); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("second approval: %v", err)
	}
	f := waitFix(t, e.Store, write.ID)
	if f.State != store.FixHealed {
		t.Fatalf("write text: %+v", f)
	}
	c1, _ := e.Store.GetCell(ctx, cells["c1"].ID)
	if c1.State != store.CellHealed || c1.Context["hidden"] != false || readText(t, e, c1.Ref) != text {
		t.Fatalf("c1 after: %+v", c1)
	}
	if b, _ := e.Store.GetFix(ctx, band.ID); b.State != store.FixLifted {
		t.Fatalf("bandage not lifted: %+v", b)
	}

	rep, err := e.Report(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if h := rep.Summary.Healing; h.Healed != 2 || h.Waiting != 0 || h.CellsHealed != 2 {
		t.Fatalf("report healing: %+v", h)
	}
}

func waitFix(t *testing.T, s *store.Store, id int64) *store.Fix {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		f, err := s.GetFix(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if f.State != store.FixApproved && f.State != store.FixApplied {
			return f
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("fix not finished in time")
	return nil
}

func readText(t *testing.T, e *Engine, ref string) string {
	t.Helper()
	rc, err := e.Files.Get(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return string(b)
}
