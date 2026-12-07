// Package store is the engine's PostgreSQL access layer.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"hexilo/engine/events"
	"hexilo/engine/llm"
	"hexilo/engine/queen"
)

// ErrNotFound is returned when a row does not exist.
var ErrNotFound = errors.New("store: not found")

// Querier is satisfied by *pgxpool.Pool and pgx.Tx.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store wraps the connection pool.
type Store struct {
	Pool *pgxpool.Pool
}

// Run states.
const (
	RunQueued    = "queued"
	RunMapping   = "mapping"
	RunScanning  = "scanning"
	RunVerifying = "verifying"
	RunCompleted = "completed"
	RunFailed    = "failed"
)

// Cell states.
const (
	CellPending   = "pending"
	CellScanning  = "scanning"
	CellClean     = "clean"
	CellSuspected = "suspected"
	CellIssue     = "issue"
	CellError     = "error"
)

// MaxCellAttempts is how many times a cell is claimed before it is marked error.
const MaxCellAttempts = 3

type Run struct {
	ID              int64           `json:"id"`
	HiveID          int64           `json:"hive_id"`
	MissionName     string          `json:"mission"`
	Mission         json.RawMessage `json:"-"`
	State           string          `json:"state"`
	BudgetUSD       float64         `json:"budget_usd"`
	CostUSD         float64         `json:"cost_usd"`
	BudgetExhausted bool            `json:"budget_exhausted"`
	Error           *string         `json:"error,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	StartedAt       *time.Time      `json:"started_at,omitempty"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
}

type NewCell struct {
	Key     string
	Type    string
	Ref     string
	Context map[string]any
	Demand  float64
}

type Cell struct {
	ID        int64          `json:"id"`
	RunID     int64          `json:"run_id"`
	Key       string         `json:"key"`
	Type      string         `json:"type"`
	Ref       string         `json:"ref"`
	Context   map[string]any `json:"context"`
	Demand    float64        `json:"demand"`
	State     string         `json:"state"`
	ClaimedBy *string        `json:"claimed_by,omitempty"`
	Attempts  int            `json:"attempts"`
	Error     *string        `json:"error,omitempty"`
}

type Finding struct {
	ID            int64      `json:"id"`
	RunID         int64      `json:"run_id"`
	CellID        int64      `json:"cell_id"`
	CellKey       string     `json:"cell_key"`
	Skill         string     `json:"skill"`
	Severity      string     `json:"severity"`
	Title         string     `json:"title"`
	Evidence      []string   `json:"evidence"`
	SuggestedFix  string     `json:"suggested_fix"`
	Confidence    float64    `json:"confidence"`
	State         string     `json:"state"`
	MergedInto    *int64     `json:"merged_into,omitempty"`
	VerdictReason *string    `json:"verdict_reason,omitempty"`
	VerifiedBy    *string    `json:"verified_by,omitempty"`
	VerifiedAt    *time.Time `json:"verified_at,omitempty"`
	// BroadcastVersion is the queen's broadcast the bee worked under.
	BroadcastVersion int `json:"broadcast_version"`
}

type SkillRun struct {
	Skill    string
	Bee      string
	Status   string // ok | error | timeout
	Duration time.Duration
	Findings int
	Error    string
}

// ---------- missions ----------

// UpsertMission stores a loaded mission definition.
func (s *Store) UpsertMission(ctx context.Context, name string, definition []byte, checksum string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO missions (name, definition, checksum) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET definition = EXCLUDED.definition, checksum = EXCLUDED.checksum, updated_at = now()
		WHERE missions.checksum <> EXCLUDED.checksum`, name, definition, checksum)
	return err
}

// ---------- runs ----------

// CreateRun upserts the hive and inserts a queued run, inside tx.
func CreateRun(ctx context.Context, tx pgx.Tx, hiveKind, hiveKey, hiveName, missionName string, snapshot []byte, budgetUSD float64) (int64, error) {
	var hiveID int64
	err := tx.QueryRow(ctx, `
		INSERT INTO hives (kind, key, name) VALUES ($1, $2, $3)
		ON CONFLICT (kind, key) DO UPDATE SET name = EXCLUDED.name
		RETURNING id`, hiveKind, hiveKey, hiveName).Scan(&hiveID)
	if err != nil {
		return 0, fmt.Errorf("store: upsert hive: %w", err)
	}
	var runID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO runs (hive_id, mission_name, mission, budget_usd) VALUES ($1, $2, $3, $4)
		RETURNING id`, hiveID, missionName, snapshot, budgetUSD).Scan(&runID)
	if err != nil {
		return 0, fmt.Errorf("store: insert run: %w", err)
	}
	return runID, nil
}

const runCols = `id, hive_id, mission_name, mission, state, budget_usd::float8, cost_usd::float8, budget_exhausted, error, created_at, started_at, finished_at`

func scanRun(row pgx.Row) (*Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.HiveID, &r.MissionName, &r.Mission, &r.State, &r.BudgetUSD, &r.CostUSD,
		&r.BudgetExhausted, &r.Error, &r.CreatedAt, &r.StartedAt, &r.FinishedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

// GetRun loads one run.
func (s *Store) GetRun(ctx context.Context, id int64) (*Run, error) {
	return scanRun(s.Pool.QueryRow(ctx, `SELECT `+runCols+` FROM runs WHERE id = $1`, id))
}

// ListRuns returns the most recent runs.
func (s *Store) ListRuns(ctx context.Context, limit int) ([]Run, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+runCols+` FROM runs ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []Run{}
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		runs = append(runs, *r)
	}
	return runs, rows.Err()
}

// SetRunState moves a run to a new state. started_at is set on the first
// move to scanning, finished_at on completed/failed.
// The change and its live event commit together when q is a transaction.
func SetRunState(ctx context.Context, q Querier, id int64, state string) error {
	if _, err := q.Exec(ctx, `
		UPDATE runs SET state = $2,
			started_at  = CASE WHEN $2 = 'mapping' THEN COALESCE(started_at, now()) ELSE started_at END,
			finished_at = CASE WHEN $2 IN ('completed', 'failed') THEN now() ELSE finished_at END
		WHERE id = $1`, id, state); err != nil {
		return err
	}
	return events.Publish(ctx, q, id, events.TypeRun, map[string]any{"state": state})
}

// FailRun marks a run failed with a reason.
func (s *Store) FailRun(ctx context.Context, id int64, reason string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE runs SET state = 'failed', error = $2, finished_at = now() WHERE id = $1 AND state <> 'completed'`, id, reason)
	if err == nil && tag.RowsAffected() > 0 {
		notify(ctx, s.Pool, id, events.TypeRun, map[string]any{"state": RunFailed, "error": reason})
	}
	return err
}

// notify publishes an event outside a transaction. The change it describes
// is already committed, so a failure is only logged: clients reload state
// when they reconnect.
func notify(ctx context.Context, q events.Execer, runID int64, typ string, data map[string]any) {
	if err := events.Publish(ctx, q, runID, typ, data); err != nil {
		slog.Warn("publish event", "run", runID, "type", typ, "err", err)
	}
}

// LogLine is one line of a run's log.
type LogLine struct {
	ID    int64     `json:"id"`
	Level string    `json:"level"`
	Msg   string    `json:"msg"`
	Time  time.Time `json:"time"`
}

// Log adds a line to a run's log and publishes it to live viewers. Logging
// never fails the caller: errors are only reported.
func (s *Store) Log(ctx context.Context, runID int64, level, msg string) {
	if err := AppendLog(ctx, s.Pool, runID, level, msg); err != nil {
		slog.Warn("run log", "run", runID, "err", err)
	}
}

// AppendLog stores a log line and publishes it. Inside a transaction both
// happen on commit.
func AppendLog(ctx context.Context, q Querier, runID int64, level, msg string) error {
	var l LogLine
	err := q.QueryRow(ctx, `INSERT INTO run_log (run_id, level, msg) VALUES ($1, $2, $3) RETURNING id, created_at`,
		runID, level, msg).Scan(&l.ID, &l.Time)
	if err != nil {
		return err
	}
	return events.Publish(ctx, q, runID, events.TypeLog, map[string]any{"id": l.ID, "level": level, "msg": msg})
}

// RecentLog returns a run's last limit log lines, oldest first.
func (s *Store) RecentLog(ctx context.Context, runID int64, limit int) ([]LogLine, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id, level, msg, created_at FROM (
		SELECT id, level, msg, created_at FROM run_log WHERE run_id = $1 ORDER BY id DESC LIMIT $2) t ORDER BY id`, runID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LogLine, error) {
		var l LogLine
		err := r.Scan(&l.ID, &l.Level, &l.Msg, &l.Time)
		return l, err
	})
}

// ---------- cells ----------

// InsertCells adds cells to a run. Re-inserting the same key is a no-op, so
// a retried map job is safe.
func InsertCells(ctx context.Context, tx pgx.Tx, runID int64, cells []NewCell) error {
	batch := &pgx.Batch{}
	for _, c := range cells {
		batch.Queue(`INSERT INTO cells (run_id, key, type, ref, context, demand) VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (run_id, key) DO NOTHING`, runID, c.Key, c.Type, c.Ref, c.Context, c.Demand)
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	return events.Publish(ctx, tx, runID, events.TypeCells, map[string]any{"count": len(cells)})
}

const cellCols = `id, run_id, key, type, ref, context, demand, state, claimed_by, attempts, error`

func scanCell(row pgx.Row) (*Cell, error) {
	var c Cell
	err := row.Scan(&c.ID, &c.RunID, &c.Key, &c.Type, &c.Ref, &c.Context, &c.Demand, &c.State, &c.ClaimedBy, &c.Attempts, &c.Error)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

// ClaimCell gives a bee the highest-demand pending cell of a run. Concurrent
// bees (in any number of engine processes) never get the same cell: the row
// lock is taken with FOR UPDATE SKIP LOCKED. Returns nil when none are left.
func (s *Store) ClaimCell(ctx context.Context, runID int64, bee string) (*Cell, error) {
	c, err := scanCell(s.Pool.QueryRow(ctx, `
		UPDATE cells SET state = 'scanning', claimed_by = $2, claimed_at = now(), attempts = attempts + 1, updated_at = now()
		WHERE id = (
			SELECT id FROM cells
			WHERE run_id = $1 AND state = 'pending'
			ORDER BY demand DESC, id
			LIMIT 1
			FOR UPDATE SKIP LOCKED)
		RETURNING `+cellCols, runID, bee))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err == nil {
		notify(ctx, s.Pool, runID, events.TypeCell, map[string]any{"id": c.ID, "state": CellScanning, "bee": bee})
	}
	return c, err
}

// ReleaseCell returns a claimed cell to pending (e.g. on shutdown).
func (s *Store) ReleaseCell(ctx context.Context, cellID int64, bee string) error {
	var runID int64
	err := s.Pool.QueryRow(ctx, `UPDATE cells SET state = 'pending', claimed_by = NULL, claimed_at = NULL, attempts = GREATEST(attempts - 1, 0), updated_at = now()
		WHERE id = $1 AND state = 'scanning' AND claimed_by = $2 RETURNING run_id`, cellID, bee).Scan(&runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil {
		notify(ctx, s.Pool, runID, events.TypeCell, map[string]any{"id": cellID, "state": CellPending, "bee": nil})
	}
	return err
}

// ResetStaleClaims recovers cells whose bee died (engine crash). Cells that
// already used all attempts are marked error instead.
func (s *Store) ResetStaleClaims(ctx context.Context, runID int64, olderThan time.Duration) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE cells SET
			state = CASE WHEN attempts >= $3 THEN 'error' ELSE 'pending' END,
			error = CASE WHEN attempts >= $3 THEN 'abandoned after ' || attempts || ' attempts' ELSE error END,
			claimed_by = NULL, claimed_at = NULL, updated_at = now()
		WHERE run_id = $1 AND state = 'scanning' AND claimed_at < now() - make_interval(secs => $2)`,
		runID, olderThan.Seconds(), MaxCellAttempts)
	if err == nil && tag.RowsAffected() > 0 {
		notify(ctx, s.Pool, runID, events.TypeCells, map[string]any{"count": tag.RowsAffected()})
	}
	return tag.RowsAffected(), err
}

// CompleteCell stores a bee's results for one cell in a single transaction.
// It only applies if the bee still holds the claim.
func (s *Store) CompleteCell(ctx context.Context, cell *Cell, bee, state, errText string, version int,
	reports []Report, dismissed []Escalation, runs []SkillRun) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE cells SET state = $3, error = NULLIF($4, ''), claimed_by = NULL, updated_at = now()
			WHERE id = $1 AND state = 'scanning' AND claimed_by = $2`, cell.ID, bee, state, errText)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("store: cell %d no longer claimed by %s", cell.ID, bee)
		}
		suspected := 0
		for _, r := range reports {
			f := r.Finding
			st, reason, by := "suspected", "", ""
			if r.Dropped != "" {
				st, reason, by = "rejected", r.Dropped, fmt.Sprintf("broadcast v%d", version)
			} else {
				suspected++
			}
			var id int64
			if err := tx.QueryRow(ctx, `INSERT INTO findings (run_id, cell_id, skill, severity, title, evidence, suggested_fix, confidence,
					state, verdict_reason, verified_by, verified_at, broadcast_version)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, ''), NULLIF($11, ''), CASE WHEN $11 = '' THEN NULL ELSE now() END, $12)
				RETURNING id`,
				cell.RunID, cell.ID, f.Skill, f.Severity, f.Title, f.Evidence, f.SuggestedFix, f.Confidence, st, reason, by, version).Scan(&id); err != nil {
				return err
			}
			if r.Escalation != nil {
				if err := insertEscalation(ctx, tx, cell, version, *r.Escalation, &id); err != nil {
					return err
				}
			}
		}
		for _, e := range dismissed {
			if err := insertEscalation(ctx, tx, cell, version, e, nil); err != nil {
				return err
			}
		}
		batch := &pgx.Batch{}
		for _, r := range runs {
			batch.Queue(`INSERT INTO skill_runs (run_id, cell_id, skill, bee, status, duration_ms, findings_count, error)
				VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''))`,
				cell.RunID, cell.ID, r.Skill, r.Bee, r.Status, r.Duration.Milliseconds(), r.Findings, r.Error)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return events.Publish(ctx, tx, cell.RunID, events.TypeCell, map[string]any{
			"id": cell.ID, "state": state, "bee": nil, "suspected": suspected, "error": nullIfEmpty(errText)})
	})
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// CellCounts returns the number of cells per state.
func (s *Store) CellCounts(ctx context.Context, runID int64) (map[string]int, error) {
	return countBy(ctx, s.Pool, `SELECT state, count(*) FROM cells WHERE run_id = $1 GROUP BY state`, runID)
}

// ListCells returns all cells of a run, highest demand first.
func (s *Store) ListCells(ctx context.Context, runID int64) ([]Cell, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+cellCols+` FROM cells WHERE run_id = $1 ORDER BY demand DESC, id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cell{}
	for rows.Next() {
		c, err := scanCell(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// ---------- findings and verification ----------

const findingCols = `f.id, f.run_id, f.cell_id, c.key, f.skill, f.severity, f.title, f.evidence, f.suggested_fix,
	f.confidence, f.state, f.merged_into, f.verdict_reason, f.verified_by, f.verified_at, f.broadcast_version`

func scanFindings(rows pgx.Rows) ([]Finding, error) {
	defer rows.Close()
	out := []Finding{}
	for rows.Next() {
		var f Finding
		if err := rows.Scan(&f.ID, &f.RunID, &f.CellID, &f.CellKey, &f.Skill, &f.Severity, &f.Title, &f.Evidence,
			&f.SuggestedFix, &f.Confidence, &f.State, &f.MergedInto, &f.VerdictReason, &f.VerifiedBy, &f.VerifiedAt, &f.BroadcastVersion); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// ListFindings returns a run's findings, optionally filtered by state,
// most severe first.
func (s *Store) ListFindings(ctx context.Context, runID int64, state string) ([]Finding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+findingCols+` FROM findings f JOIN cells c ON c.id = f.cell_id
		WHERE f.run_id = $1 AND ($2 = '' OR f.state = $2)
		ORDER BY array_position(ARRAY['critical','high','medium','low','info'], f.severity), f.id`, runID, state)
	if err != nil {
		return nil, err
	}
	return scanFindings(rows)
}

// SuspectedCells returns the cells that still have unverified findings.
func (s *Store) SuspectedCells(ctx context.Context, runID int64) ([]Cell, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+cellCols+` FROM cells
		WHERE run_id = $1 AND id IN (SELECT cell_id FROM findings WHERE run_id = $1 AND state = 'suspected')
		ORDER BY demand DESC, id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Cell{}
	for rows.Next() {
		c, err := scanCell(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// SuspectedFindings returns one cell's unverified findings.
func (s *Store) SuspectedFindings(ctx context.Context, cellID int64) ([]Finding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+findingCols+` FROM findings f JOIN cells c ON c.id = f.cell_id
		WHERE f.cell_id = $1 AND f.state = 'suspected' ORDER BY f.id`, cellID)
	if err != nil {
		return nil, err
	}
	return scanFindings(rows)
}

// ApplyVerdicts stores the queen's decisions and settles the cell:
// issue if any finding is confirmed, otherwise clean.
func (s *Store) ApplyVerdicts(ctx context.Context, cellID int64, verdicts []queen.Verdict) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		state := map[string]string{queen.Confirm: "confirmed", queen.Reject: "rejected", queen.Merge: "merged"}
		// Merge targets must be updated after their own verdict, so apply non-merges first.
		ordered := make([]queen.Verdict, 0, len(verdicts))
		for _, v := range verdicts {
			if v.Decision != queen.Merge {
				ordered = append(ordered, v)
			}
		}
		for _, v := range verdicts {
			if v.Decision == queen.Merge {
				ordered = append(ordered, v)
			}
		}
		for _, v := range ordered {
			var mergeInto *int64
			if v.Decision == queen.Merge {
				mergeInto = &v.MergeInto
			}
			if _, err := tx.Exec(ctx, `UPDATE findings SET state = $3, merged_into = $4, verdict_reason = $5, verified_by = $6, verified_at = now()
				WHERE id = $1 AND cell_id = $2 AND state = 'suspected'`,
				v.FindingID, cellID, state[v.Decision], mergeInto, v.Reason, v.By); err != nil {
				return err
			}
		}
		var runID int64
		var cellState string
		if err := tx.QueryRow(ctx, `UPDATE cells SET updated_at = now(), state = CASE
				WHEN EXISTS (SELECT 1 FROM findings WHERE cell_id = $1 AND state = 'confirmed') THEN 'issue'
				ELSE 'clean' END
			WHERE id = $1 RETURNING run_id, state`, cellID).Scan(&runID, &cellState); err != nil {
			return err
		}
		counts, err := countBy(ctx, tx, `SELECT state, count(*) FROM findings WHERE cell_id = $1 GROUP BY state`, cellID)
		if err != nil {
			return err
		}
		data := map[string]any{"id": cellID, "state": cellState}
		for _, st := range []string{"suspected", "confirmed", "rejected", "merged"} {
			data[st] = counts[st]
		}
		return events.Publish(ctx, tx, runID, events.TypeCell, data)
	})
}

// CellFindingCounts returns finding counts per cell and state, for the live view.
func (s *Store) CellFindingCounts(ctx context.Context, runID int64) (map[int64]map[string]int, error) {
	rows, err := s.Pool.Query(ctx, `SELECT cell_id, state, count(*) FROM findings WHERE run_id = $1 GROUP BY cell_id, state`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]map[string]int{}
	for rows.Next() {
		var id int64
		var st string
		var n int
		if err := rows.Scan(&id, &st, &n); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]int{}
		}
		out[id][st] = n
	}
	return out, rows.Err()
}

// ListCellFindings returns one cell's findings, most severe first.
func (s *Store) ListCellFindings(ctx context.Context, runID, cellID int64) ([]Finding, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+findingCols+` FROM findings f JOIN cells c ON c.id = f.cell_id
		WHERE f.run_id = $1 AND f.cell_id = $2
		ORDER BY array_position(ARRAY['critical','high','medium','low','info'], f.severity), f.id`, runID, cellID)
	if err != nil {
		return nil, err
	}
	return scanFindings(rows)
}

// ---------- summary ----------

// Summary aggregates a run for the API and reports.
type Summary struct {
	Cells        map[string]int `json:"cells"`
	Findings     map[string]int `json:"findings"`
	SkillRuns    int            `json:"skill_runs"`
	SkillErrors  int            `json:"skill_errors"`
	SkillSeconds float64        `json:"skill_seconds"`
	LLMCalls     int            `json:"llm_calls"`
	InputTokens  int64          `json:"input_tokens"`
	OutputTokens int64          `json:"output_tokens"`
	CacheReadTok int64          `json:"cache_read_tokens"`
	LLMCostUSD   float64        `json:"llm_cost_usd"`
	// LLM spend charged to cells; run-level calls (checkpoints, chat) are in
	// LLMCostUSD only. Average per page = CellCostUSD / pages.
	CellCostUSD    float64        `json:"cell_cost_usd"`
	MaxCellCostUSD float64        `json:"max_cell_cost_usd"`
	ConfirmedBySev map[string]int `json:"confirmed_by_severity"`
	Fixes          map[string]int `json:"fixes"` // fixes (not bandages) by state
	// The queen's broadcast version, and escalations by state.
	BroadcastVersion int            `json:"broadcast_version"`
	Escalations      map[string]int `json:"escalations"`
}

// RunSummary returns counts, compute time and token spend for a run.
func (s *Store) RunSummary(ctx context.Context, runID int64) (*Summary, error) {
	var sum Summary
	var err error
	if sum.Cells, err = s.CellCounts(ctx, runID); err != nil {
		return nil, err
	}
	if sum.Findings, err = countBy(ctx, s.Pool, `SELECT state, count(*) FROM findings WHERE run_id = $1 GROUP BY state`, runID); err != nil {
		return nil, err
	}
	if sum.Escalations, err = s.EscalationCounts(ctx, runID); err != nil {
		return nil, err
	}
	if sum.BroadcastVersion, err = s.BroadcastVersion(ctx, runID); err != nil {
		return nil, err
	}
	if sum.Fixes, err = s.FixCounts(ctx, runID); err != nil {
		return nil, err
	}
	if sum.ConfirmedBySev, err = countBy(ctx, s.Pool, `SELECT severity, count(*) FROM findings WHERE run_id = $1 AND state = 'confirmed' GROUP BY severity`, runID); err != nil {
		return nil, err
	}
	err = s.Pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status <> 'ok'), COALESCE(sum(duration_ms), 0) / 1000.0
		FROM skill_runs WHERE run_id = $1`, runID).Scan(&sum.SkillRuns, &sum.SkillErrors, &sum.SkillSeconds)
	if err != nil {
		return nil, err
	}
	err = s.Pool.QueryRow(ctx, `SELECT count(*), COALESCE(sum(input_tokens), 0), COALESCE(sum(output_tokens), 0),
		COALESCE(sum(cache_read_tokens), 0), COALESCE(sum(cost_usd), 0)::float8 FROM llm_calls WHERE run_id = $1`, runID).
		Scan(&sum.LLMCalls, &sum.InputTokens, &sum.OutputTokens, &sum.CacheReadTok, &sum.LLMCostUSD)
	if err != nil {
		return nil, err
	}
	err = s.Pool.QueryRow(ctx, `SELECT COALESCE(sum(c), 0)::float8, COALESCE(max(c), 0)::float8 FROM
		(SELECT sum(cost_usd) AS c FROM llm_calls WHERE run_id = $1 AND cell_id IS NOT NULL GROUP BY cell_id) t`, runID).
		Scan(&sum.CellCostUSD, &sum.MaxCellCostUSD)
	if err != nil {
		return nil, err
	}
	return &sum, nil
}

func countBy(ctx context.Context, q Querier, sql string, args ...any) (map[string]int, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// ---------- budget and cost ----------

type cellKey struct{}

// WithCell marks ctx as working on one cell: LLM calls recorded under it
// are charged to that cell as well as the run.
func WithCell(ctx context.Context, cellID int64) context.Context {
	return context.WithValue(ctx, cellKey{}, cellID)
}

// CellFrom returns the cell set by WithCell, or 0.
func CellFrom(ctx context.Context) int64 {
	id, _ := ctx.Value(cellKey{}).(int64)
	return id
}

// CellCost is the LLM spend charged to one cell.
type CellCost struct {
	CellID  int64   `json:"cell_id"`
	Key     string  `json:"key"`
	Calls   int     `json:"calls"`
	CostUSD float64 `json:"cost_usd"`
}

// CellCosts returns LLM spend per cell for a run, most expensive first.
// Cells with no LLM calls are left out.
func (s *Store) CellCosts(ctx context.Context, runID int64) ([]CellCost, error) {
	rows, err := s.Pool.Query(ctx, `SELECT l.cell_id, c.key, count(*), COALESCE(sum(l.cost_usd), 0)::float8
		FROM llm_calls l JOIN cells c ON c.id = l.cell_id
		WHERE l.run_id = $1 GROUP BY l.cell_id, c.key ORDER BY 4 DESC, 1`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CellCost{}
	for rows.Next() {
		var c CellCost
		if err := rows.Scan(&c.CellID, &c.Key, &c.Calls, &c.CostUSD); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RunBudget implements queen.Budget for one run.
type RunBudget struct {
	Store   *Store
	RunID   int64
	Role    llm.Role
	Purpose string
	// OnUnknownPrice is called when a model has no price entry.
	OnUnknownPrice func(model string)
}

// Allow reports whether the run is still under its budget. A budget of 0
// means no cap. The cap is checked before each call, so a single call can
// overshoot it slightly; the next one is then refused.
func (b *RunBudget) Allow(ctx context.Context) (bool, error) {
	var budget, cost float64
	if err := b.Store.Pool.QueryRow(ctx, `SELECT budget_usd::float8, cost_usd::float8 FROM runs WHERE id = $1`, b.RunID).Scan(&budget, &cost); err != nil {
		return false, err
	}
	if budget > 0 && cost >= budget {
		tag, err := b.Store.Pool.Exec(ctx, `UPDATE runs SET budget_exhausted = true WHERE id = $1 AND NOT budget_exhausted`, b.RunID)
		if err == nil && tag.RowsAffected() > 0 {
			notify(ctx, b.Store.Pool, b.RunID, events.TypeRun, map[string]any{"budget_exhausted": true})
			b.Store.Log(ctx, b.RunID, "warn", "LLM budget reached: the remaining findings are checked by rules only")
		}
		return false, err
	}
	return true, nil
}

// Record stores the call and adds its cost to the run, atomically.
func (b *RunBudget) Record(ctx context.Context, c queen.Call) error {
	cost, known := llm.Cost(c.Model, c.Usage)
	if !known && b.OnUnknownPrice != nil {
		b.OnUnknownPrice(c.Model)
	}
	errText := ""
	if c.Err != nil {
		errText = c.Err.Error()
	}
	return pgx.BeginFunc(ctx, b.Store.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO llm_calls (run_id, role, purpose, model, input_tokens, output_tokens,
				cache_read_tokens, cache_write_tokens, cost_usd, duration_ms, error, cell_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''), NULLIF($12, 0))`,
			b.RunID, string(b.Role), b.Purpose, c.Model, c.Usage.InputTokens, c.Usage.OutputTokens,
			c.Usage.CacheReadTokens, c.Usage.CacheWriteTokens, cost, c.Duration, errText, CellFrom(ctx)); err != nil {
			return err
		}
		var total float64
		if err := tx.QueryRow(ctx, `UPDATE runs SET cost_usd = cost_usd + $2 WHERE id = $1 RETURNING cost_usd::float8`, b.RunID, cost).Scan(&total); err != nil {
			return err
		}
		return events.Publish(ctx, tx, b.RunID, events.TypeRun, map[string]any{"cost_usd": total})
	})
}
