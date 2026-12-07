package skill

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ErrTimeout is returned when a skill exceeds its hard timeout.
var ErrTimeout = errors.New("skill: timeout")

// containerOverhead bounds the docker create/copy/remove steps around a
// container skill. The skill's own Timeout applies only to its execution.
const containerOverhead = 2 * time.Minute

// Executor runs a skill on one cell, whatever its runner.
type Executor struct {
	Docker *DockerRunner // nil disables container skills
	Model  ModelRunner   // nil disables model skills (role cards)
}

// Run applies the skill's timeout, runs it, and validates the output.
func (e *Executor) Run(ctx context.Context, s *Skill, cell Cell, content []byte) ([]Finding, error) {
	var (
		out []Finding
		err error
	)
	switch s.Runner {
	case RunnerBuiltin:
		tctx, cancel := context.WithTimeout(ctx, s.Timeout)
		defer cancel()
		out, err = runBuiltin(tctx, s, cell, content)
		if errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, s.Name, s.Timeout)
		}
	case RunnerContainer:
		if e.Docker == nil {
			return nil, fmt.Errorf("skill %s: container skills are disabled", s.Name)
		}
		// Building a missing image must not count against the timeout.
		if err := e.Docker.EnsureImage(ctx, s); err != nil {
			return nil, err
		}
		octx, cancel := context.WithTimeout(ctx, s.Timeout+containerOverhead)
		defer cancel()
		out, err = e.Docker.Run(octx, s, cell, content)
	case RunnerModel:
		if e.Model == nil {
			return nil, fmt.Errorf("skill %s: no LLM provider for model skills", s.Name)
		}
		tctx, cancel := context.WithTimeout(ctx, s.Timeout)
		defer cancel()
		out, err = e.Model(tctx, s, cell, content)
		if errors.Is(tctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, s.Name, s.Timeout)
		}
	default:
		return nil, fmt.Errorf("skill %s: unknown runner %q", s.Name, s.Runner)
	}
	if err != nil {
		return nil, err
	}
	return Normalize(s.Name, out)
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
