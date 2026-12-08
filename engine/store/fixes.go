package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"hexilo/engine/events"
)

// Cell states added by healing.
const (
	CellBandaged = "bandaged"
	CellFixReady = "fix_ready"
	CellHealed   = "healed"
)

// RunHealing: bandages and fixes are being prepared (after verifying).
const RunHealing = "healing"

// Fix states.
const (
	FixProposed = "proposed"
	FixApproved = "approved"
	FixApplied  = "applied"
	FixHealed   = "healed"
	FixFailed   = "failed"
	FixDeclined = "declined"
	FixLifted   = "lifted" // a bandage taken off once the cell healed
)

// ErrConflict is returned when a fix is not in a state that allows the change.
var ErrConflict = errors.New("store: fix is not in a state that allows this")

// Fix is a prepared bandage or fix for one confirmed finding.
type Fix struct {
	ID         int64           `json:"id"`
	RunID      int64           `json:"run_id"`
	CellID     int64           `json:"cell_id"`
	CellKey    string          `json:"cell_key"`
	FindingID  int64           `json:"finding_id"`
	Kind       string          `json:"kind"`
	Action     string          `json:"action"`
	Apply      string          `json:"apply"`
	Policy     string          `json:"policy"`
	State      string          `json:"state"`
	Summary    string          `json:"summary"`
	Before     string          `json:"before"`
	After      string          `json:"after"`
	BeforeRef  string          `json:"-"`
	AfterRef   string          `json:"-"`
	PreparedBy string          `json:"prepared_by"`
	DecidedBy  *string         `json:"decided_by,omitempty"`
	Proof      json.RawMessage `json:"proof,omitempty"`
	Change     json.RawMessage `json:"change,omitempty"` // code fixes: files, proof test, diff, test runs, branch
	Pack       json.RawMessage `json:"pack,omitempty"`   // website fixes: the fix pack (engine/fixpack)
	Error      *string         `json:"error,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	DecidedAt  *time.Time      `json:"decided_at,omitempty"`
	AppliedAt  *time.Time      `json:"applied_at,omitempty"`
	CheckedAt  *time.Time      `json:"checked_at,omitempty"`
}

// NewFix is a proposal to store.
type NewFix struct {
	RunID, CellID, FindingID           int64
	Kind, Action, Apply, Policy        string
	Summary, Before, After, PreparedBy string
	Change                             any // nil, or a code change (stored as JSON)
	Pack                               any // nil, or a fix pack (stored as JSON)
}

const fixCols = `x.id, x.run_id, x.cell_id, c.key, x.finding_id, x.kind, x.action, x.apply, x.policy, x.state,
	x.summary, x.before, x.after, x.before_ref, x.after_ref, x.prepared_by, x.decided_by, x.proof, x.change, x.pack, x.error,
	x.created_at, x.decided_at, x.applied_at, x.checked_at`

func scanFixes(rows pgx.Rows) ([]Fix, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Fix, error) {
		var f Fix
		err := r.Scan(&f.ID, &f.RunID, &f.CellID, &f.CellKey, &f.FindingID, &f.Kind, &f.Action, &f.Apply, &f.Policy,
			&f.State, &f.Summary, &f.Before, &f.After, &f.BeforeRef, &f.AfterRef, &f.PreparedBy, &f.DecidedBy,
			&f.Proof, &f.Change, &f.Pack, &f.Error, &f.CreatedAt, &f.DecidedAt, &f.AppliedAt, &f.CheckedAt)
		return f, err
	})
}

// InsertFix stores a proposal. A finding has at most one fix of each kind,
// so a retried heal stage does not duplicate them: it returns 0 if one exists.
func (s *Store) InsertFix(ctx context.Context, n NewFix) (int64, error) {
	var id int64
	var change, pack []byte
	for _, x := range []struct {
		v   any
		out *[]byte
	}{{n.Change, &change}, {n.Pack, &pack}} {
		if x.v == nil {
			continue
		}
		b, err := json.Marshal(x.v)
		if err != nil {
			return 0, err
		}
		*x.out = b
	}
	err := s.Pool.QueryRow(ctx, `INSERT INTO fixes (run_id, cell_id, finding_id, kind, action, apply, policy, summary, before, after, prepared_by, change, pack)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) ON CONFLICT (finding_id, kind) DO NOTHING RETURNING id`,
		n.RunID, n.CellID, n.FindingID, n.Kind, n.Action, n.Apply, n.Policy, n.Summary, n.Before, n.After, n.PreparedBy, change, pack).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	s.publishFix(ctx, n.RunID, id, n.CellID, FixProposed)
	return id, nil
}

// GetFix returns one fix.
func (s *Store) GetFix(ctx context.Context, id int64) (*Fix, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+fixCols+` FROM fixes x JOIN cells c ON c.id = x.cell_id WHERE x.id = $1`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanFixes(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return &out[0], nil
}

// ListFixes returns a run's fixes; cellID > 0 limits them to one cell.
func (s *Store) ListFixes(ctx context.Context, runID, cellID int64) ([]Fix, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+fixCols+` FROM fixes x JOIN cells c ON c.id = x.cell_id
		WHERE x.run_id = $1 AND ($2 = 0 OR x.cell_id = $2) ORDER BY x.cell_id, x.kind, x.id`, runID, cellID)
	if err != nil {
		return nil, err
	}
	return scanFixes(rows)
}

// HasFix reports whether a finding already has a fix of this kind.
func (s *Store) HasFix(ctx context.Context, findingID int64, kind string) (bool, error) {
	var ok bool
	err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM fixes WHERE finding_id = $1 AND kind = $2)`, findingID, kind).Scan(&ok)
	return ok, err
}

// transition moves a fix from one of the allowed states to another, setting
// extra columns. It returns ErrConflict if the fix is in another state.
func (s *Store) transition(ctx context.Context, id int64, from []string, to string, set string, args ...any) (*Fix, error) {
	sql := `UPDATE fixes SET state = $2` + set + ` WHERE id = $1 AND state = ANY($3) RETURNING run_id, cell_id`
	var runID, cellID int64
	err := s.Pool.QueryRow(ctx, sql, append([]any{id, to, from}, args...)...).Scan(&runID, &cellID)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, gerr := s.GetFix(ctx, id); gerr != nil {
			return nil, gerr
		}
		return nil, ErrConflict
	}
	if err != nil {
		return nil, err
	}
	s.publishFix(ctx, runID, id, cellID, to)
	return s.GetFix(ctx, id)
}

// ApproveFix approves a proposed fix. by is "policy" or "person"; after,
// when not nil, replaces the prepared change (a person edited it).
func (s *Store) ApproveFix(ctx context.Context, id int64, by string, after *string) (*Fix, error) {
	return s.transition(ctx, id, []string{FixProposed}, FixApproved,
		`, decided_by = $4, decided_at = now(), after = COALESCE($5, after), error = NULL`, by, after)
}

// DeclineFix declines a proposed fix.
func (s *Store) DeclineFix(ctx context.Context, id int64) (*Fix, error) {
	return s.transition(ctx, id, []string{FixProposed}, FixDeclined, `, decided_by = 'person', decided_at = now()`)
}

// RetryFix sends a failed fix back for another re-check (a person changed
// their site again, or the check hit a passing problem).
func (s *Store) RetryFix(ctx context.Context, id int64) (*Fix, error) {
	return s.transition(ctx, id, []string{FixFailed}, FixApproved, `, error = NULL`)
}

// ReproposeFix replaces a stale proposal (the content changed under it) and
// asks for approval again.
func (s *Store) ReproposeFix(ctx context.Context, id int64, before, after, by, note string) (*Fix, error) {
	return s.transition(ctx, id, []string{FixApproved, FixProposed}, FixProposed,
		`, before = $4, after = $5, prepared_by = $6, error = $7, decided_by = NULL, decided_at = NULL`, before, after, by, note)
}

// MarkApplied records that a fix (or bandage) is on.
func (s *Store) MarkApplied(ctx context.Context, id int64, beforeRef, afterRef string) (*Fix, error) {
	return s.transition(ctx, id, []string{FixApproved}, FixApplied,
		`, applied_at = now(), before_ref = $4, after_ref = $5`, beforeRef, afterRef)
}

// MarkChecked records a re-check: healed with proof, or failed with what is
// still wrong.
func (s *Store) MarkChecked(ctx context.Context, id int64, healed bool, proof any, errText string) (*Fix, error) {
	b, err := json.Marshal(proof)
	if err != nil {
		return nil, err
	}
	to := FixFailed
	if healed {
		to = FixHealed
	}
	var e *string
	if errText != "" {
		e = &errText
	}
	return s.transition(ctx, id, []string{FixApproved, FixApplied}, to, `, checked_at = now(), proof = $4, error = $5`, b, e)
}

// FailFix records that applying a fix failed before any re-check.
func (s *Store) FailFix(ctx context.Context, id int64, errText string) (*Fix, error) {
	return s.transition(ctx, id, []string{FixApproved, FixApplied}, FixFailed, `, error = $4`, errText)
}

// LiftBandages takes the bandages off a healed cell.
func (s *Store) LiftBandages(ctx context.Context, cellID int64) error {
	rows, err := s.Pool.Query(ctx, `UPDATE fixes SET state = 'lifted' WHERE cell_id = $1 AND kind = 'bandage' AND state = 'applied'
		RETURNING id, run_id`, cellID)
	if err != nil {
		return err
	}
	type lifted struct{ id, run int64 }
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lifted, error) {
		var l lifted
		return l, r.Scan(&l.id, &l.run)
	})
	for _, l := range out {
		s.publishFix(ctx, l.run, l.id, cellID, FixLifted)
	}
	return err
}

// ApprovedFixes returns a cell's approved fixes (and applied ones never
// re-checked), bandages first.
func (s *Store) ApprovedFixes(ctx context.Context, cellID int64) ([]Fix, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+fixCols+` FROM fixes x JOIN cells c ON c.id = x.cell_id
		WHERE x.cell_id = $1 AND (x.state = 'approved' OR (x.state = 'applied' AND x.kind = 'fix' AND x.checked_at IS NULL))
		ORDER BY x.kind, x.id`, cellID)
	if err != nil {
		return nil, err
	}
	return scanFixes(rows)
}

// UpdateFixContent replaces what a fix was prepared against and its change.
func (s *Store) UpdateFixContent(ctx context.Context, id int64, before, after string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE fixes SET before = $2, after = $3 WHERE id = $1`, id, before, after)
	return err
}

// SetFixChange replaces a code fix's change record (e.g. with its branch).
func (s *Store) SetFixChange(ctx context.Context, id int64, change any) error {
	b, err := json.Marshal(change)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE fixes SET change = $2 WHERE id = $1`, id, b)
	return err
}

// GetFinding returns one finding.
func (s *Store) GetFinding(ctx context.Context, id int64) (*Finding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+findingCols+` FROM findings f JOIN cells c ON c.id = f.cell_id WHERE f.id = $1`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanFindings(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return &out[0], nil
}

// RecordSkillRun stores one skill execution outside a scan (a re-check).
func (s *Store) RecordSkillRun(ctx context.Context, cell *Cell, r SkillRun) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO skill_runs (run_id, cell_id, skill, bee, status, duration_ms, findings_count, error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''))`,
		cell.RunID, cell.ID, r.Skill, r.Bee, r.Status, r.Duration.Milliseconds(), r.Findings, r.Error)
	return err
}

// PendingApplies lists cells with approved fixes, or applied fixes that were
// never re-checked (the engine stopped in between): work to resume.
func (s *Store) PendingApplies(ctx context.Context) ([][2]int64, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT run_id, cell_id FROM fixes
		WHERE state = 'approved' OR (state = 'applied' AND kind = 'fix' AND checked_at IS NULL)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]int64, error) {
		var p [2]int64
		return p, r.Scan(&p[0], &p[1])
	})
}

// ProposedAutoFixes returns a run's proposed fixes that the engine can apply
// and that need no text from a person ("Approve all").
func (s *Store) ProposedAutoFixes(ctx context.Context, runID int64) ([]Fix, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+fixCols+` FROM fixes x JOIN cells c ON c.id = x.cell_id
		WHERE x.run_id = $1 AND x.state = 'proposed' AND x.apply = 'auto' AND x.after <> '' ORDER BY x.cell_id, x.kind, x.id`, runID)
	if err != nil {
		return nil, err
	}
	return scanFixes(rows)
}

// ConfirmedFindings returns a cell's confirmed findings.
func (s *Store) ConfirmedFindings(ctx context.Context, cellID int64) ([]Finding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+findingCols+` FROM findings f JOIN cells c ON c.id = f.cell_id
		WHERE f.cell_id = $1 AND f.state = 'confirmed' ORDER BY f.id`, cellID)
	if err != nil {
		return nil, err
	}
	return scanFindings(rows)
}

// IssueCells returns a run's cells with confirmed findings that are not healed.
func (s *Store) IssueCells(ctx context.Context, runID int64) ([]Cell, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+cellCols+` FROM cells WHERE run_id = $1 AND state IN ('issue', 'bandaged', 'fix_ready')
		ORDER BY demand DESC, id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Cell
	for rows.Next() {
		c, err := scanCell(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// GetCell returns one cell.
func (s *Store) GetCell(ctx context.Context, id int64) (*Cell, error) {
	return scanCell(s.Pool.QueryRow(ctx, `SELECT `+cellCols+` FROM cells WHERE id = $1`, id))
}

// SetCellContent points a cell at new content (ref "" keeps it) and merges
// keys into its context.
func (s *Store) SetCellContent(ctx context.Context, cellID int64, ref string, patch map[string]any) error {
	b, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	_, err = s.Pool.Exec(ctx, `UPDATE cells SET ref = COALESCE(NULLIF($2, ''), ref),
		context = context || $3::jsonb, updated_at = now() WHERE id = $1`, cellID, ref, string(b))
	return err
}

// RefreshCellState sets a healing cell's state from its findings and fixes:
//
//	healed     every confirmed finding has a healed fix
//	fix_ready  a fix waits for approval
//	bandaged   a bandage is on
//	issue      otherwise
func (s *Store) RefreshCellState(ctx context.Context, cellID int64) (string, error) {
	var runID int64
	var state string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			WITH f AS (SELECT id FROM findings WHERE cell_id = $1 AND state = 'confirmed'),
			     x AS (SELECT * FROM fixes WHERE cell_id = $1)
			SELECT c.run_id, CASE
				WHEN NOT EXISTS (SELECT 1 FROM f) THEN c.state
				WHEN NOT EXISTS (SELECT 1 FROM f WHERE NOT EXISTS (
					SELECT 1 FROM x WHERE x.finding_id = f.id AND x.kind = 'fix' AND x.state = 'healed')) THEN 'healed'
				WHEN EXISTS (SELECT 1 FROM x WHERE x.state = 'proposed') THEN 'fix_ready'
				WHEN EXISTS (SELECT 1 FROM x WHERE x.kind = 'bandage' AND x.state = 'applied') THEN 'bandaged'
				ELSE 'issue' END
			FROM cells c WHERE c.id = $1 FOR UPDATE`, cellID).Scan(&runID, &state)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE cells SET state = $2, updated_at = now() WHERE id = $1 AND state <> $2`, cellID, state)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		return events.Publish(ctx, tx, runID, events.TypeCell, map[string]any{"id": cellID, "state": state})
	})
	return state, err
}

// FixCounts counts a run's fixes by state.
func (s *Store) FixCounts(ctx context.Context, runID int64) (map[string]int, error) {
	return countBy(ctx, s.Pool, `SELECT state, count(*) FROM fixes WHERE run_id = $1 AND kind = 'fix' GROUP BY state`, runID)
}

func (s *Store) publishFix(ctx context.Context, runID, id, cellID int64, state string) {
	notify(ctx, s.Pool, runID, events.TypeFix, map[string]any{"id": id, "cell_id": cellID, "state": state})
}
