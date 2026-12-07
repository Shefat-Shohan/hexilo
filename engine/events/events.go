// Package events carries live run updates from the engine to the web app.
//
// Events travel through Postgres NOTIFY on one channel. Publishing inside a
// transaction means an event is delivered only if the change it describes is
// committed, and any engine process can publish while the API process
// listens. A Hub holds one listening connection and fans events out to
// subscribers (one per open browser stream).
//
// Events are small hints ("cell 12 is now issue"), not a log of record: a
// subscriber that falls behind is dropped and reconnects, reloading the
// current state from the database.
package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Channel is the Postgres NOTIFY channel.
const Channel = "swarm_events"

// Postgres refuses NOTIFY payloads of 8000 bytes or more.
const maxPayload = 7900

// Event types.
const (
	TypeRun   = "run"   // run fields changed: state, cost_usd, budget_exhausted, error
	TypeCell  = "cell"  // a cell changed: id, state, bee, finding counts
	TypeCells = "cells" // cells were added (map done): reload the cell list
	TypeLog   = "log"   // a line for the run's log: id, level, msg
	TypeFix   = "fix"   // a fix or bandage changed: id, cell_id, state
	// TypeBroadcast: the queen's broadcast has a new version: version, author, reason.
	TypeBroadcast = "broadcast"
	// TypeChat: a chat message was added: id, role.
	TypeChat = "chat"
)

// Event is one update for one run.
type Event struct {
	RunID int64          `json:"run_id"`
	Type  string         `json:"type"`
	Data  map[string]any `json:"data"`
	Time  time.Time      `json:"time"`
}

// Execer is satisfied by *pgxpool.Pool and pgx.Tx.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Publish sends an event. Inside a transaction it is delivered on commit.
// Too-large events are dropped with a warning: they are hints, not data.
func Publish(ctx context.Context, q Execer, runID int64, typ string, data map[string]any) error {
	b, err := json.Marshal(Event{RunID: runID, Type: typ, Data: data, Time: time.Now().UTC()})
	if err != nil {
		return err
	}
	if len(b) > maxPayload {
		slog.Warn("event too large; dropped", "run", runID, "type", typ, "bytes", len(b))
		return nil
	}
	_, err = q.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, string(b))
	return err
}

// Hub listens on the channel and fans events out by run.
type Hub struct {
	mu   sync.Mutex
	subs map[int64]map[*sub]struct{}
}

type sub struct {
	ch   chan Event
	once sync.Once
}

func (s *sub) close() { s.once.Do(func() { close(s.ch) }) }

// subscriberBuffer is how far a subscriber may lag before it is dropped.
const subscriberBuffer = 256

func NewHub() *Hub { return &Hub{subs: map[int64]map[*sub]struct{}{}} }

// Subscribe returns a channel of the run's events and a cancel func. The
// channel is closed when cancelled, or when the subscriber falls too far
// behind (the caller should then reload and subscribe again).
func (h *Hub) Subscribe(runID int64) (<-chan Event, func()) {
	s := &sub{ch: make(chan Event, subscriberBuffer)}
	h.mu.Lock()
	if h.subs[runID] == nil {
		h.subs[runID] = map[*sub]struct{}{}
	}
	h.subs[runID][s] = struct{}{}
	h.mu.Unlock()
	return s.ch, func() {
		h.mu.Lock()
		delete(h.subs[runID], s)
		if len(h.subs[runID]) == 0 {
			delete(h.subs, runID)
		}
		h.mu.Unlock()
		s.close()
	}
}

// Dispatch delivers an event to the run's subscribers.
func (h *Hub) Dispatch(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[ev.RunID] {
		select {
		case s.ch <- ev:
		default:
			// Too slow: drop it; the client reconnects and reloads.
			delete(h.subs[ev.RunID], s)
			s.close()
		}
	}
}

// Run listens until ctx is done, reconnecting after errors.
func (h *Hub) Run(ctx context.Context, pool *pgxpool.Pool) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := h.listen(ctx, pool)
		if ctx.Err() != nil {
			return
		}
		slog.Warn("event listener stopped; reconnecting", "err", err, "in", backoff)
		// Events may have been missed: end every stream so clients reload.
		h.dropAll()
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *Hub) listen(ctx context.Context, pool *pgxpool.Pool) error {
	pooled, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// LISTEN state belongs to the connection: take it out of the pool.
	conn := pooled.Hijack()
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var ev Event
		if err := json.Unmarshal([]byte(n.Payload), &ev); err != nil {
			slog.Warn("bad event payload", "err", err)
			continue
		}
		h.Dispatch(ev)
	}
}

func (h *Hub) dropAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for runID, subs := range h.subs {
		for s := range subs {
			s.close()
		}
		delete(h.subs, runID)
	}
}
