package skill

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrTimeout is returned when a skill exceeds its hard timeout.
var ErrTimeout = errors.New("skill: timeout")

// containerOverhead bounds starting a container skill's worker. The skill's
// own Timeout applies to each cell.
const containerOverhead = 2 * time.Minute

// Executor runs skills, whatever their runner.
type Executor struct {
	Docker *DockerRunner // nil disables container skills
	Model  ModelRunner   // nil disables model skills (role cards)
}

// Run runs one skill on one cell in a session of its own. Use a Session to
// run many cells: container skills then keep their worker between cells.
func (e *Executor) Run(ctx context.Context, s *Skill, cell Cell, content []byte) ([]Finding, error) {
	sess := e.NewSession()
	defer sess.Close()
	return sess.Run(ctx, s, cell, content)
}

// Run applies the skill's timeout, runs it, and validates the output.
func (s *Session) Run(ctx context.Context, sk *Skill, cell Cell, content []byte) ([]Finding, error) {
	var (
		out []Finding
		err error
	)
	switch sk.Runner {
	case RunnerBuiltin:
		tctx, cancel := context.WithTimeout(ctx, sk.Timeout)
		defer cancel()
		out, err = runBuiltin(tctx, sk, cell, content)
		if errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, sk.Name, sk.Timeout)
		}
	case RunnerContainer:
		if s.e.Docker == nil {
			return nil, fmt.Errorf("skill %s: container skills are disabled", sk.Name)
		}
		out, err = s.runContainer(ctx, sk, cell, content)
	case RunnerModel:
		if s.e.Model == nil {
			return nil, fmt.Errorf("skill %s: no LLM provider for model skills", sk.Name)
		}
		tctx, cancel := context.WithTimeout(ctx, sk.Timeout)
		defer cancel()
		out, err = s.e.Model(tctx, sk, cell, content)
		if errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, sk.Name, sk.Timeout)
		}
	default:
		return nil, fmt.Errorf("skill %s: unknown runner %q", sk.Name, sk.Runner)
	}
	if err != nil {
		return nil, err
	}
	return Normalize(sk.Name, out)
}

// runBuiltin runs fn in a goroutine so a stuck rule still honours the timeout.
func runBuiltin(ctx context.Context, s *Skill, cell Cell, content []byte) ([]Finding, error) {
	type result struct {
		out []Finding
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer func() {
			if r := recover(); r != nil {
				ch <- result{err: fmt.Errorf("skill %s panicked: %v", s.Name, r)}
			}
		}()
		out, err := s.fn(ctx, cell, content)
		ch <- result{out, err}
	}()
	select {
	case r := <-ch:
		return r.out, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
