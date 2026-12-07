package swarm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"hexilo/engine/heal"
	"hexilo/engine/store"
)

// A person's decisions on proposed fixes (the approval UI).

// ApproveFix approves a proposed fix, optionally with an edited change, and
// queues it to be applied and re-checked.
func (e *Engine) ApproveFix(ctx context.Context, id int64, after *string) (*store.Fix, error) {
	f, err := e.Store.GetFix(ctx, id)
	if err != nil {
		return nil, err
	}
	if f.State != store.FixProposed {
		return nil, store.ErrConflict
	}
	text := f.After
	if after != nil {
		text = *after
	}
	if f.Kind == heal.KindFix && f.Apply == heal.ApplyAuto && strings.TrimSpace(text) == "" {
		return nil, heal.ErrNeedsInput
	}
	if f, err = e.Store.ApproveFix(ctx, id, "person", after); err != nil {
		return nil, err
	}
	return f, e.queueApply(ctx, f)
}

// DeclineFix declines a proposed fix.
func (e *Engine) DeclineFix(ctx context.Context, id int64) (*store.Fix, error) {
	f, err := e.Store.DeclineFix(ctx, id)
	if err != nil {
		return nil, err
	}
	if _, err := e.Store.RefreshCellState(ctx, f.CellID); err != nil {
		return nil, err
	}
	e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Declined %q on %s", f.Action, shortKey(f.CellKey)))
	return f, nil
}

// RecheckFix re-checks a fix that failed its last re-check (for a manual
// fix: the person changed their site again).
func (e *Engine) RecheckFix(ctx context.Context, id int64) (*store.Fix, error) {
	f, err := e.Store.RetryFix(ctx, id)
	if err != nil {
		return nil, err
	}
	return f, e.queueApply(ctx, f)
}

// ApproveAll approves every proposed fix of a run that the engine can apply
// and that needs no text from a person. It returns how many it approved.
func (e *Engine) ApproveAll(ctx context.Context, runID int64) (int, error) {
	fixes, err := e.Store.ProposedAutoFixes(ctx, runID)
	if err != nil {
		return 0, err
	}
	n := 0
	cells := map[int64]*store.Fix{}
	for _, f := range fixes {
		af, err := e.Store.ApproveFix(ctx, f.ID, "person", nil)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return n, err
		}
		n++
		cells[f.CellID] = af
	}
	for _, f := range cells {
		if err := e.queueApply(ctx, f); err != nil {
			return n, err
		}
	}
	if n > 0 {
		e.Store.Log(ctx, runID, "info", fmt.Sprintf("Approved %d fix%s", n, plural2(n, "es")))
	}
	return n, nil
}

func (e *Engine) queueApply(ctx context.Context, f *store.Fix) error {
	_, err := e.river.Insert(ctx, ApplyArgs{RunID: f.RunID, CellID: f.CellID}, nil)
	return err
}

// resumeApplies queues cells whose approved fixes were not finished (the
// engine stopped, or a queue insert failed after an approval).
func (e *Engine) resumeApplies(ctx context.Context) {
	pending, err := e.Store.PendingApplies(ctx)
	if err != nil {
		slog.Error("resume fixes", "err", err)
		return
	}
	for _, p := range pending {
		if _, err := e.river.Insert(ctx, ApplyArgs{RunID: p[0], CellID: p[1]}, nil); err != nil {
			slog.Error("resume fixes", "cell", p[1], "err", err)
		}
	}
	if len(pending) > 0 {
		slog.Info("resumed approved fixes", "cells", len(pending))
	}
}
