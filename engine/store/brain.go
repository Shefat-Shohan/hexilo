package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"hexilo/engine/broadcast"
	"hexilo/engine/events"
	"hexilo/engine/skill"
)

// ---------- reports and escalations (written by CompleteCell) ----------

// Report is a bee's report on a cell, as it goes to the board.
type Report struct {
	skill.Finding
	// Dropped: the broadcast's ignore filter that dropped it (stored as a
	// rejected finding with this reason, so it stays visible).
	Dropped string
	// Escalation: set when a stronger brain decided to report it.
	Escalation *Escalation
}

// Escalation is a bee handing a report (or a whole cell) up to a stronger
// brain, with that brain's decision.
type Escalation struct {
	Skill          string         `json:"skill"`
	FromBrain      string         `json:"from_brain"` // rule | bee
	Reason         string         `json:"reason"`
	Finding        *skill.Finding `json:"finding,omitempty"`
	State          string         `json:"state"` // reported | dismissed | unresolved
	DecidedBy      string         `json:"decided_by"`
	DecisionReason string         `json:"decision_reason"`
}

// Escalation states.
const (
	EscReported   = "reported"
	EscDismissed  = "dismissed"
	EscUnresolved = "unresolved"
)

func insertEscalation(ctx context.Context, tx pgx.Tx, cell *Cell, version int, e Escalation, findingID *int64) error {
	var finding []byte
	if e.Finding != nil {
		var err error
		if finding, err = json.Marshal(e.Finding); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `INSERT INTO escalations (run_id, cell_id, skill, from_brain, reason, finding, state, decided_by,
			decision_reason, finding_id, broadcast_version)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		cell.RunID, cell.ID, e.Skill, e.FromBrain, e.Reason, finding, e.State, e.DecidedBy, e.DecisionReason, findingID, version)
	return err
}

// EscalationRow is a stored escalation.
type EscalationRow struct {
	ID      int64  `json:"id"`
	CellID  int64  `json:"cell_id"`
	CellKey string `json:"cell_key"`
	Escalation
	FindingID        *int64    `json:"finding_id,omitempty"`
	BroadcastVersion int       `json:"broadcast_version"`
	CreatedAt        time.Time `json:"created_at"`
}

// ListEscalations returns a run's escalations; cellID > 0 limits them to one cell.
func (s *Store) ListEscalations(ctx context.Context, runID, cellID int64) ([]EscalationRow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT e.id, e.cell_id, c.key, e.skill, e.from_brain, e.reason, e.finding, e.state,
			e.decided_by, e.decision_reason, e.finding_id, e.broadcast_version, e.created_at
		FROM escalations e JOIN cells c ON c.id = e.cell_id
		WHERE e.run_id = $1 AND ($2 = 0 OR e.cell_id = $2) ORDER BY e.id`, runID, cellID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (EscalationRow, error) {
		var e EscalationRow
		var finding []byte
		err := r.Scan(&e.ID, &e.CellID, &e.CellKey, &e.Skill, &e.FromBrain, &e.Reason, &finding, &e.State,
			&e.DecidedBy, &e.DecisionReason, &e.FindingID, &e.BroadcastVersion, &e.CreatedAt)
		if err == nil && len(finding) > 0 {
			e.Finding = &skill.Finding{}
			err = json.Unmarshal(finding, e.Finding)
		}
		return e, err
	})
}

// EscalationCounts counts a run's escalations by state.
func (s *Store) EscalationCounts(ctx context.Context, runID int64) (map[string]int, error) {
	return countBy(ctx, s.Pool, `SELECT state, count(*) FROM escalations WHERE run_id = $1 GROUP BY state`, runID)
}

// ---------- broadcasts ----------

// BroadcastRow is a stored broadcast version.
type BroadcastRow struct {
	broadcast.Broadcast
	Author    string    `json:"author"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// ErrNoBroadcast is returned for a run that has no broadcast yet.
var ErrNoBroadcast = errors.New("store: run has no broadcast yet")

// AddBroadcast stores the next version of a run's broadcast (b.Version is
// set here) and makes it current. Bees pick it up on their next claim.
func (s *Store) AddBroadcast(ctx context.Context, runID int64, b broadcast.Broadcast, author, reason string) (int, error) {
	if err := b.Normalize(); err != nil {
		return 0, err
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		return addBroadcast(ctx, tx, runID, &b, author, reason)
	})
	return b.Version, err
}

// ChangeBroadcast applies a change to the run's current broadcast and stores
// the result as the next version. The run row is locked, so two changes at
// once both land instead of one overwriting the other.
func (s *Store) ChangeBroadcast(ctx context.Context, runID int64, c broadcast.Change, author string) (int, error) {
	var version int
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var cur int
		if err := tx.QueryRow(ctx, `SELECT broadcast_version FROM runs WHERE id = $1 FOR UPDATE`, runID).Scan(&cur); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		b := broadcast.Broadcast{Version: cur}
		if cur > 0 {
			var body []byte
			if err := tx.QueryRow(ctx, `SELECT body FROM broadcasts WHERE run_id = $1 AND version = $2`, runID, cur).Scan(&body); err != nil {
				return err
			}
			if err := json.Unmarshal(body, &b); err != nil {
				return err
			}
		}
		n, err := b.Apply(c)
		if err != nil {
			return &InvalidError{err.Error()}
		}
		if err := addBroadcast(ctx, tx, runID, &n, author, c.Reason); err != nil {
			return err
		}
		version = n.Version
		return nil
	})
	return version, err
}

// InvalidError is input that cannot be applied; its message is safe to show.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

func addBroadcast(ctx context.Context, tx pgx.Tx, runID int64, b *broadcast.Broadcast, author, reason string) error {
	if err := tx.QueryRow(ctx, `UPDATE runs SET broadcast_version = broadcast_version + 1 WHERE id = $1
		RETURNING broadcast_version`, runID).Scan(&b.Version); err != nil {
		return err
	}
	body, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO broadcasts (run_id, version, body, author, reason) VALUES ($1, $2, $3, $4, $5)`,
		runID, b.Version, body, author, reason); err != nil {
		return err
	}
	msg := fmt.Sprintf("Queen's broadcast v%d", b.Version)
	switch {
	case b.Version == 1:
		msg += ": " + b.Goal
	case reason != "":
		msg += " (" + who(author) + "): " + reason
	default:
		msg += " (" + who(author) + ")"
	}
	if err := AppendLog(ctx, tx, runID, "info", msg); err != nil {
		return err
	}
	return events.Publish(ctx, tx, runID, events.TypeBroadcast, map[string]any{"version": b.Version, "author": author, "reason": reason})
}

func who(author string) string {
	switch {
	case author == "person":
		return "sent by you"
	case author == "mission":
		return "from the mission"
	case len(author) > 6 && author[:6] == "queen:":
		return "the queen steered"
	}
	return author
}

// BroadcastVersion returns a run's current broadcast version (0 = none).
func (s *Store) BroadcastVersion(ctx context.Context, runID int64) (int, error) {
	var v int
	err := s.Pool.QueryRow(ctx, `SELECT broadcast_version FROM runs WHERE id = $1`, runID).Scan(&v)
	return v, err
}

// GetBroadcast returns one version of a run's broadcast; version 0 means the current one.
func (s *Store) GetBroadcast(ctx context.Context, runID int64, version int) (*BroadcastRow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT body, author, reason, created_at FROM broadcasts
		WHERE run_id = $1 AND version = CASE WHEN $2 = 0 THEN (SELECT broadcast_version FROM runs WHERE id = $1) ELSE $2 END`, runID, version)
	if err != nil {
		return nil, err
	}
	out, err := scanBroadcasts(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNoBroadcast
	}
	return &out[0], nil
}

// ListBroadcasts returns every version of a run's broadcast, oldest first.
func (s *Store) ListBroadcasts(ctx context.Context, runID int64) ([]BroadcastRow, error) {
	rows, err := s.Pool.Query(ctx, `SELECT body, author, reason, created_at FROM broadcasts WHERE run_id = $1 ORDER BY version`, runID)
	if err != nil {
		return nil, err
	}
	return scanBroadcasts(rows)
}

func scanBroadcasts(rows pgx.Rows) ([]BroadcastRow, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (BroadcastRow, error) {
		var b BroadcastRow
		var body []byte
		if err := r.Scan(&body, &b.Author, &b.Reason, &b.CreatedAt); err != nil {
			return b, err
		}
		return b, json.Unmarshal(body, &b.Broadcast)
	})
}

// ReportCounts counts a run's reports so far by skill and title, with their
// average confidence, for the queen's steering.
type ReportCount struct {
	Skill      string  `json:"skill"`
	Title      string  `json:"title"`
	Cells      int     `json:"cells"`
	Confidence float64 `json:"avg_confidence"`
	Dropped    int     `json:"dropped"`
}

// ReportCounts returns the most frequent reports of a run.
func (s *Store) ReportCounts(ctx context.Context, runID int64, limit int) ([]ReportCount, error) {
	rows, err := s.Pool.Query(ctx, `SELECT skill, title, count(DISTINCT cell_id), avg(confidence)::float8,
			count(*) FILTER (WHERE verified_by LIKE 'broadcast%')
		FROM findings WHERE run_id = $1 GROUP BY skill, title ORDER BY count(DISTINCT cell_id) DESC, skill, title LIMIT $2`, runID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ReportCount, error) {
		var c ReportCount
		return c, r.Scan(&c.Skill, &c.Title, &c.Cells, &c.Confidence, &c.Dropped)
	})
}

// ---------- chat ----------

// ChatMessage is one message of a run's chat with the queen.
type ChatMessage struct {
	ID             int64             `json:"id"`
	RunID          int64             `json:"run_id"`
	Role           string            `json:"role"` // person | queen
	Text           string            `json:"text"`
	CellID         *int64            `json:"cell_id,omitempty"`
	Proposal       *broadcast.Change `json:"proposal,omitempty"`
	AppliedVersion *int              `json:"applied_version,omitempty"`
	By             string            `json:"by,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
}

// AddChat stores a chat message.
func (s *Store) AddChat(ctx context.Context, m ChatMessage) (*ChatMessage, error) {
	var proposal []byte
	if m.Proposal != nil {
		var err error
		if proposal, err = json.Marshal(m.Proposal); err != nil {
			return nil, err
		}
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO chat_messages (run_id, role, text, cell_id, proposal, by)
			VALUES ($1, $2, $3, $4, $5, $6) RETURNING id, created_at`,
			m.RunID, m.Role, m.Text, m.CellID, proposal, m.By).Scan(&m.ID, &m.CreatedAt); err != nil {
			return err
		}
		return events.Publish(ctx, tx, m.RunID, events.TypeChat, map[string]any{"id": m.ID, "role": m.Role})
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

const chatCols = `id, run_id, role, text, cell_id, proposal, applied_version, by, created_at`

func scanChat(rows pgx.Rows) ([]ChatMessage, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ChatMessage, error) {
		var m ChatMessage
		var proposal []byte
		if err := r.Scan(&m.ID, &m.RunID, &m.Role, &m.Text, &m.CellID, &proposal, &m.AppliedVersion, &m.By, &m.CreatedAt); err != nil {
			return m, err
		}
		if len(proposal) > 0 {
			m.Proposal = &broadcast.Change{}
			return m, json.Unmarshal(proposal, m.Proposal)
		}
		return m, nil
	})
}

// ListChat returns a run's chat, oldest first, at most the last limit messages.
func (s *Store) ListChat(ctx context.Context, runID int64, limit int) ([]ChatMessage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT * FROM (SELECT `+chatCols+` FROM chat_messages WHERE run_id = $1 ORDER BY id DESC LIMIT $2) m ORDER BY id`, runID, limit)
	if err != nil {
		return nil, err
	}
	return scanChat(rows)
}

// GetChat returns one chat message.
func (s *Store) GetChat(ctx context.Context, id int64) (*ChatMessage, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+chatCols+` FROM chat_messages WHERE id = $1`, id)
	if err != nil {
		return nil, err
	}
	out, err := scanChat(rows)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNotFound
	}
	return &out[0], nil
}

// MarkProposalApplied records the broadcast version a chat proposal became.
// It fails with ErrConflict if the proposal was already sent.
func (s *Store) MarkProposalApplied(ctx context.Context, id int64, version int) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE chat_messages SET applied_version = $2 WHERE id = $1 AND applied_version IS NULL AND proposal IS NOT NULL`, id, version)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	var runID int64
	if err := s.Pool.QueryRow(ctx, `SELECT run_id FROM chat_messages WHERE id = $1`, id).Scan(&runID); err == nil {
		notify(ctx, s.Pool, runID, events.TypeChat, map[string]any{"id": id, "applied_version": version})
	}
	return nil
}
