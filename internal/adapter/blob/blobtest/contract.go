// Package blobtest is the contract every BlobStore driver must pass. Each
// driver's test calls Run with a fresh, empty store.
package blobtest

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase/port"
)

const (
	keyA = "aaaaaaaaaaaaaaaa0000000000000001"
	keyB = "bbbbbbbbbbbbbbbb0000000000000002"
)

type failingReader struct{ sent bool }

func (f *failingReader) Read(p []byte) (int, error) {
	if !f.sent {
		f.sent = true
		return copy(p, "partial"), nil
	}
	return 0, errors.New("stream broke")
}

func read(t *testing.T, s port.BlobStore, key string, off, length int64) string {
	t.Helper()
	rc, err := s.Get(context.Background(), key, off, length)
	if err != nil {
		t.Fatalf("Get(%s, %d, %d): %v", key, off, length, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return string(b)
}

func Run(t *testing.T, s port.BlobStore) {
	ctx := context.Background()

	t.Run("put then get", func(t *testing.T) {
		n, err := s.Put(ctx, keyA, strings.NewReader("hello world"))
		if err != nil || n != 11 {
			t.Fatalf("Put = %d, %v", n, err)
		}
		if got := read(t, s, keyA, 0, -1); got != "hello world" {
			t.Errorf("got %q", got)
		}
		if size, err := s.Stat(ctx, keyA); err != nil || size != 11 {
			t.Errorf("Stat = %d, %v", size, err)
		}
	})

	t.Run("ranges", func(t *testing.T) {
		if got := read(t, s, keyA, 6, -1); got != "world" {
			t.Errorf("offset to end: %q", got)
		}
		if got := read(t, s, keyA, 0, 5); got != "hello" {
			t.Errorf("prefix: %q", got)
		}
		if got := read(t, s, keyA, 4, 3); got != "o w" {
			t.Errorf("middle: %q", got)
		}
	})

	t.Run("put replaces", func(t *testing.T) {
		if _, err := s.Put(ctx, keyA, strings.NewReader("v2")); err != nil {
			t.Fatal(err)
		}
		if got := read(t, s, keyA, 0, -1); got != "v2" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("large content", func(t *testing.T) {
		big := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MiB
		n, err := s.Put(ctx, keyB, bytes.NewReader(big))
		if err != nil || n != int64(len(big)) {
			t.Fatalf("Put = %d, %v", n, err)
		}
		if got := read(t, s, keyB, int64(len(big))-4, -1); got != "cdef" {
			t.Errorf("tail: %q", got)
		}
	})

	t.Run("list", func(t *testing.T) {
		var keys []string
		err := s.List(ctx, func(key string, size int64) error {
			keys = append(keys, key)
			return nil
		})
		sort.Strings(keys)
		if err != nil || len(keys) != 2 || keys[0] != keyA || keys[1] != keyB {
			t.Errorf("List = %v, %v", keys, err)
		}
	})

	t.Run("missing key", func(t *testing.T) {
		const missing = "cccccccccccccccc0000000000000003"
		if _, err := s.Get(ctx, missing, 0, -1); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Get err = %v", err)
		}
		if _, err := s.Stat(ctx, missing); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("Stat err = %v", err)
		}
		if err := s.Delete(ctx, missing); err != nil {
			t.Errorf("Delete of a missing key should succeed: %v", err)
		}
	})

	t.Run("failed put leaves nothing", func(t *testing.T) {
		const key = "dddddddddddddddd0000000000000004"
		if _, err := s.Put(ctx, key, &failingReader{}); err == nil {
			t.Fatal("Put should fail")
		}
		if _, err := s.Stat(ctx, key); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("a failed Put left an object behind: %v", err)
		}
	})

	t.Run("delete", func(t *testing.T) {
		if err := s.Delete(ctx, keyA); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Stat(ctx, keyA); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("still there: %v", err)
		}
	})
}
