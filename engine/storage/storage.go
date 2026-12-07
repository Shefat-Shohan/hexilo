// Package storage stores run files (crawled pages, cloned repos, reports)
// behind a key-based interface. The database keeps keys such as
// "reports/<run-id>/summary.json", never disk paths, so switching from
// LocalStorage to an S3-compatible backend is a config change.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrNotFound is returned by Get when the key does not exist.
var ErrNotFound = errors.New("storage: key not found")

// ErrInvalidKey is returned when a key is empty, absolute or escapes the root.
var ErrInvalidKey = errors.New("storage: invalid key")

// Storage is the interface every backend implements.
type Storage interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	// Delete removes a key. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// List returns all keys that start with prefix, sorted.
	List(ctx context.Context, prefix string) ([]string, error)
}

// ValidateKey checks that key is a clean, relative, slash-separated path.
func ValidateKey(key string) error {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") || strings.Contains(key, ":") {
		return fmt.Errorf("%w: %q", ErrInvalidKey, key)
	}
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: %q", ErrInvalidKey, key)
		}
	}
	return nil
}
