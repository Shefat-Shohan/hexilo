package skill

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDoubleWords(t *testing.T) {
	out, err := doubleWords(context.Background(), Cell{}, []byte("Welcome to the the hive.\nWe have 10 10 bees.\nAll good"))
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || len(out[0].Evidence) != 1 || !strings.Contains(out[0].Evidence[0], "the the") {
		t.Fatalf("got %+v", out)
	}
	out, _ = doubleWords(context.Background(), Cell{}, []byte("nothing repeated here"))
	if len(out) != 0 {
		t.Fatalf("false positive: %+v", out)
	}
}

func TestEmptyText(t *testing.T) {
	if out, _ := emptyText(context.Background(), Cell{}, []byte("  \n ")); len(out) != 1 {
		t.Fatal("empty text not reported")
	}
	if out, _ := emptyText(context.Background(), Cell{}, []byte("hi")); len(out) != 0 {
		t.Fatal("non-empty text reported")
	}
}

func TestNormalize(t *testing.T) {
	good := []Finding{{Skill: "spoofed", Severity: "low", Title: " t ", Confidence: 0.5}}
	out, err := Normalize("real", good)
	if err != nil {
		t.Fatal(err)
	}
	if out[0].Skill != "real" || out[0].Title != "t" || out[0].Evidence == nil {
		t.Fatalf("not normalized: %+v", out[0])
	}
	bad := map[string]Finding{
		"severity":   {Severity: "urgent", Title: "x", Confidence: 0.5},
		"confidence": {Severity: "low", Title: "x", Confidence: 1.5},
		"title":      {Severity: "low", Title: "  ", Confidence: 0.5},
	}
	for name, f := range bad {
		if _, err := Normalize("s", []Finding{f}); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	long := Finding{Severity: "low", Title: strings.Repeat("é", 400), Confidence: 0.5}
	out, _ = Normalize("s", []Finding{long})
	if !strings.HasSuffix(out[0].Title, "…") || len(out[0].Title) > maxTitleLen+4 {
		t.Fatalf("title not truncated: %d bytes", len(out[0].Title))
	}
}

func TestExecutorTimeoutAndPanic(t *testing.T) {
	r := NewRegistry()
	r.RegisterBuiltin("slow", nil, func(ctx context.Context, _ Cell, _ []byte) ([]Finding, error) {
		time.Sleep(2 * time.Second)
		return nil, nil
	})
	r.RegisterBuiltin("boom", nil, func(context.Context, Cell, []byte) ([]Finding, error) { panic("bad") })
	slow, _ := r.Get("slow")
	slow.Timeout = 50 * time.Millisecond
	e := &Executor{}
	if _, err := e.Run(context.Background(), slow, Cell{}, nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("want ErrTimeout, got %v", err)
	}
	boom, _ := r.Get("boom")
	if _, err := e.Run(context.Background(), boom, Cell{}, nil); err == nil || !strings.Contains(err.Error(), "panicked") {
		t.Fatalf("want panic error, got %v", err)
	}
}

func TestLoadManifests(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, name, "skill.yaml")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write("ok", "name: ok\nrunner: container\nimage: x:1\ntimeout: 5s\nbuild: .\n")
	write("bad", "name: bad\nrunner: container\nimage: x:1\nunknown_field: 1\n")
	r := NewRegistry()
	err := r.LoadManifests(dir)
	if err == nil || !strings.Contains(err.Error(), "unknown_field") {
		t.Fatalf("want unknown field error, got %v", err)
	}
	s, ok := r.Get("ok")
	if !ok || s.Timeout != 5*time.Second || s.Memory != "256m" || s.buildDir == "" {
		t.Fatalf("manifest not loaded: %+v", s)
	}
}

func TestArchive(t *testing.T) {
	b, err := archive(map[string][]byte{"cell.json": []byte("{}"), "cells/run_1/a.txt": []byte("hello")})
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(b))
	got := map[string]*tar.Header{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got[h.Name] = h
	}
	for _, want := range []string{"in/", "in/cell.json", "in/cells/", "in/cells/run_1/", "in/cells/run_1/a.txt", "out/"} {
		if got[want] == nil {
			t.Fatalf("missing %s in %v", want, got)
		}
	}
	if got["out/"].Uid != skillUID || got["in/cell.json"].Uid != 0 || got["in/cells/run_1/a.txt"].Mode != 0o444 {
		t.Fatal("wrong ownership or mode")
	}
	if _, err := archive(map[string][]byte{"../etc/passwd": nil}); err == nil {
		t.Fatal("escaping ref accepted")
	}
}

func TestMatchesPath(t *testing.T) {
	s := &Skill{Paths: []string{"*.js", "config/*.yaml"}}
	for p, want := range map[string]bool{"src/app.js": true, "app.ts": false, "config/a.yaml": true, "deep/config/a.yaml": false, "": true} {
		c := Cell{Context: map[string]any{}}
		if p != "" {
			c.Context["path"] = p
		}
		if got := s.MatchesPath(c); got != want {
			t.Errorf("%q: got %v", p, got)
		}
	}
	if !(&Skill{}).MatchesPath(Cell{Context: map[string]any{"path": "x.go"}}) {
		t.Error("skill without paths should match")
	}
}
