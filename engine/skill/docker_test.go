package skill

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Runs the real todo-marker container. Opt in with SWARM_DOCKER_TESTS=1.
func TestDockerRunnerTodoMarker(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run container skill tests")
	}
	ctx := context.Background()
	d := &DockerRunner{}
	if err := d.Available(ctx); err != nil {
		t.Skip(err)
	}
	r := NewRegistry()
	if err := r.LoadManifests(filepath.Join("..", "..", "skills")); err != nil {
		t.Fatal(err)
	}
	s, ok := r.Get("todo-marker")
	if !ok {
		t.Fatal("todo-marker manifest not found")
	}
	e := &Executor{Docker: d}
	cell := Cell{CellID: "1", Type: "text", Ref: "cells/run_test/1.txt", Context: map[string]any{}}
	out, err := e.Run(ctx, s, cell, []byte("Pricing: TODO add numbers\nremember the todo list\nfine line"))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 2 {
		t.Fatalf("want 2 findings, got %+v", out)
	}
	if out[0].Confidence != 0.9 || out[1].Confidence != 0.35 || out[0].Skill != "todo-marker" {
		t.Fatalf("unexpected findings: %+v", out)
	}

	clean, err := e.Run(ctx, s, cell, []byte("nothing to see"))
	if err != nil || len(clean) != 0 {
		t.Fatalf("clean text: %v %+v", err, clean)
	}
}

// One session reuses one worker container across cells, and replaces a
// worker that timed out. Opt in with SWARM_DOCKER_TESTS=1.
func TestSessionReusesWorker(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run container skill tests")
	}
	ctx := context.Background()
	d := &DockerRunner{}
	if err := d.Available(ctx); err != nil {
		t.Skip(err)
	}
	r := NewRegistry()
	if err := r.LoadManifests(filepath.Join("..", "..", "skills")); err != nil {
		t.Fatal(err)
	}
	s, _ := r.Get("todo-marker")
	sess := (&Executor{Docker: d}).NewSession()
	defer sess.Close()

	cell := Cell{CellID: "1", Type: "text", Ref: "cells/run_test/1.txt"}
	for i, text := range []string{"a TODO", "clean", "FIXME b"} {
		out, err := sess.Run(ctx, s, cell, []byte(text))
		if err != nil {
			t.Fatalf("cell %d: %v", i, err)
		}
		if want := map[int]int{0: 1, 1: 0, 2: 1}[i]; len(out) != want {
			t.Fatalf("cell %d: want %d findings, got %+v", i, want, out)
		}
	}
	w := sess.workers["todo-marker"]
	if w == nil || w.served != 3 {
		t.Fatalf("want one worker that served 3 cells, got %+v", w)
	}

	// A cell that times out stops the worker; the next cell gets a new one.
	fast := *s
	fast.Timeout = time.Nanosecond
	if _, err := sess.Run(ctx, &fast, cell, []byte("x")); !errors.Is(err, ErrTimeout) {
		t.Fatalf("want a timeout, got %v", err)
	}
	if sess.workers["todo-marker"] != nil {
		t.Fatal("timed-out worker was kept")
	}
	out, err := sess.Run(ctx, s, cell, []byte("TODO again"))
	if err != nil || len(out) != 1 {
		t.Fatalf("after timeout: %v %+v", err, out)
	}
	if nw := sess.workers["todo-marker"]; nw == nil || nw == w || nw.served != 1 {
		t.Fatal("want a fresh worker after the timeout")
	}
}
