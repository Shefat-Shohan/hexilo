package swarm

import (
	"context"
	"sync"

	"hexilo/engine/llm"
	"hexilo/engine/queen"
)

// pacedBudget lets cells be verified in parallel without blowing through the
// run's cap. The cap can only be checked before a call, and a call's cost is
// known only after it, so:
//
//   - the first call runs alone, to learn what a call costs;
//   - after that, another call starts only if the money already spent plus
//     every call in flight (each priced at the most expensive call seen so
//     far) still fits under the cap; otherwise it waits for one to finish.
//
// The cap can still be overshot by one call that costs more than any before.
// With no cap it adds nothing.
type pacedBudget struct {
	inner queen.Budget
	cap   float64

	mu       sync.Mutex
	cond     *sync.Cond
	inflight int
	spent    float64
	maxCall  float64
}

func newPacedBudget(inner queen.Budget, capUSD, spentUSD float64) *pacedBudget {
	b := &pacedBudget{inner: inner, cap: capUSD, spent: spentUSD}
	b.cond = sync.NewCond(&b.mu)
	return b
}

func (b *pacedBudget) Allow(ctx context.Context) (bool, error) {
	if b.cap <= 0 {
		return b.inner.Allow(ctx)
	}
	b.mu.Lock()
	for b.inflight > 0 && !(b.maxCall > 0 && b.spent+float64(b.inflight+1)*b.maxCall <= b.cap) {
		if ctx.Err() != nil {
			b.mu.Unlock()
			return false, ctx.Err()
		}
		b.cond.Wait()
	}
	b.inflight++
	b.mu.Unlock()

	// The inner budget is the source of truth (and marks the run exhausted).
	ok, err := b.inner.Allow(ctx)
	if !ok || err != nil {
		b.done(0)
	}
	return ok, err
}

func (b *pacedBudget) Record(ctx context.Context, c queen.Call) error {
	if b.cap <= 0 {
		return b.inner.Record(ctx, c)
	}
	// Recorded before releasing the slot, so the next Allow sees the cost.
	err := b.inner.Record(ctx, c)
	cost, _ := llm.Cost(c.Model, c.Usage)
	b.done(cost)
	return err
}

func (b *pacedBudget) done(cost float64) {
	b.mu.Lock()
	b.inflight--
	b.spent += cost
	if cost > b.maxCall {
		b.maxCall = cost
	}
	b.cond.Broadcast()
	b.mu.Unlock()
}
