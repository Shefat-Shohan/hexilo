package store

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"hexilo/engine/events"
	"hexilo/engine/skill"
)

// Sections of the image-to-website mission are cells that go round the
// build-render-compare loop: built (suspected), then clean when they match
// the design, or back to pending for another round.

// SetSection moves a section cell to state, merges patch into its context
// and, for a new round, resets its attempts. The cell event carries the
// section's score and round when patch has them.
func (s *Store) SetSection(ctx context.Context, cellID int64, state string, patch map[string]any, newRound bool) error {
	b, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var runID int64
		err := tx.QueryRow(ctx, `UPDATE cells SET state = $2, context = context || $3::jsonb, claimed_by = NULL,
				attempts = CASE WHEN $4 THEN 0 ELSE attempts END, updated_at = now()
			WHERE id = $1 RETURNING run_id`, cellID, state, string(b), newRound).Scan(&runID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		ev := map[string]any{"id": cellID, "state": state, "bee": nil}
		for _, k := range []string{"score", "round"} {
			if v, ok := patch[k]; ok {
				ev[k] = v
			}
		}
		return events.Publish(ctx, tx, runID, events.TypeCell, ev)
	})
}

// AddCell adds one cell to a run (or returns the one with the same key).
func (s *Store) AddCell(ctx context.Context, runID int64, c NewCell) (*Cell, error) {
	var out *Cell
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := InsertCells(ctx, tx, runID, []NewCell{c}); err != nil {
			return err
		}
		var err error
		out, err = scanCell(tx.QueryRow(ctx, `SELECT `+cellCols+` FROM cells WHERE run_id = $1 AND key = $2`, runID, c.Key))
		if err != nil {
			return err
		}
		// The browser fetches a fresh snapshot to show the new cell.
		return events.Publish(ctx, tx, runID, events.TypeCells, map[string]any{"count": 1})
	})
	return out, err
}

// ReportSection adds a finding to a section cell outside a bee's claim (the
// engine reports sections that never matched the design).
func (s *Store) ReportSection(ctx context.Context, cell *Cell, version int, f skill.Finding) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO findings (run_id, cell_id, skill, severity, title, evidence, suggested_fix, confidence, state, broadcast_version)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'suspected', $9)`,
			cell.RunID, cell.ID, f.Skill, f.Severity, f.Title, f.Evidence, f.SuggestedFix, f.Confidence, version); err != nil {
			return err
		}
		return events.Publish(ctx, tx, cell.RunID, events.TypeCell, map[string]any{"id": cell.ID, "state": cell.State, "bee": nil, "suspected": 1})
	})
}
