package storage

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestLocalStorageRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	if err := s.Put(ctx, "reports/run_1/summary.json", strings.NewReader(`{"ok":true}`)); err != nil {
		t.Fatalf("put: %v", err)
	}
	rc, err := s.Get(ctx, "reports/run_1/summary.json")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != `{"ok":true}` {
		t.Fatalf("got %q", b)
	}

	// Overwrite replaces content.
	if err := s.Put(ctx, "reports/run_1/summary.json", strings.NewReader("v2")); err != nil {
		t.Fatal(err)
	}
	rc, _ = s.Get(ctx, "reports/run_1/summary.json")
	b, _ = io.ReadAll(rc)
	rc.Close()
	if string(b) != "v2" {
		t.Fatalf("overwrite: got %q", b)
	}

	if err := s.Delete(ctx, "reports/run_1/summary.json"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.Get(ctx, "reports/run_1/summary.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.Delete(ctx, "reports/run_1/summary.json"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
}

func TestLocalStorageList(t *testing.T) {
	ctx := context.Background()
	s, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"pages/run_2/b.html", "pages/run_2/a.html", "pages/run_3/x.html", "reports/run_2/r.json"} {
		if err := s.Put(ctx, k, strings.NewReader("x")); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List(ctx, "pages/run_2/")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pages/run_2/a.html", "pages/run_2/b.html"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("list: got %v want %v", got, want)
	}
	all, _ := s.List(ctx, "")
	if len(all) != 4 {
		t.Fatalf("list all: got %v", all)
	}
}

func TestValidateKey(t *testing.T) {
	bad := []string{"", "/abs", "../escape", "a/../../b", "a//b", "a/./b", `a\b`, "C:/x", "a/"}
	for _, k := range bad {
		if err := ValidateKey(k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("ValidateKey(%q) = %v, want ErrInvalidKey", k, err)
		}
	}
	for _, k := range []string{"a", "repos/run_1/main.go", "reports/run-1/summary.json"} {
		if err := ValidateKey(k); err != nil {
			t.Errorf("ValidateKey(%q) = %v, want nil", k, err)
		}
	}
}

func TestLocalStorageRejectsEscapes(t *testing.T) {
	s, err := NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Put(context.Background(), "../outside.txt", strings.NewReader("x")); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("want ErrInvalidKey, got %v", err)
	}
}
