package skill

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
