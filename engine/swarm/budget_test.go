package swarm

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"hexilo/engine/llm"
	"hexilo/engine/queen"
)

// fakeBudget mimics RunBudget: refuses once recorded spend reaches the cap.
type fakeBudget struct {
	mu    sync.Mutex
	cap   float64
	spent float64
	calls int
}

func (f *fakeBudget) Allow(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spent < f.cap, nil
}

func (f *fakeBudget) Record(_ context.Context, c queen.Call) error {
	cost, _ := llm.Cost(c.Model, c.Usage)
	f.mu.Lock()
	f.spent += cost
	f.calls++
	f.mu.Unlock()
	return nil
}

// gpt-5 input is $1.25 per million tokens: 80,000 input tokens = $0.10 a call.
var tenCents = queen.Call{Model: "gpt-5", Usage: llm.Usage{InputTokens: 80_000}}

func TestPacedBudgetStaysUnderCap(t *testing.T) {
	inner := &fakeBudget{cap: 0.35}
	b := newPacedBudget(inner, 0.35, 0)
	var running, peak atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := b.Allow(context.Background())
			if err != nil || !ok {
				return
			}
			n := running.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			time.Sleep(20 * time.Millisecond)
			running.Add(-1)
			_ = b.Record(context.Background(), tenCents)
		}()
	}
	wg.Wait()
	// 0.35 fits three $0.10 calls plus at most one started before the cap was reached.
	if inner.calls < 3 || inner.calls > 4 {
		t.Fatalf("calls = %d (spent $%.2f)", inner.calls, inner.spent)
	}
	if peak.Load() < 2 {
		t.Fatalf("never ran in parallel (peak %d)", peak.Load())
	}
}

func TestPacedBudgetFirstCallAlone(t *testing.T) {
	// One call costs more than the whole cap: nothing else may start.
	inner := &fakeBudget{cap: 0.05}
	b := newPacedBudget(inner, 0.05, 0)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := b.Allow(context.Background()); ok {
				time.Sleep(10 * time.Millisecond)
				_ = b.Record(context.Background(), tenCents)
			}
		}()
	}
	wg.Wait()
	if inner.calls != 1 {
		t.Fatalf("calls = %d, want 1", inner.calls)
	}
}
