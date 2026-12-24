package local

import (
	"context"
	"strings"
	"testing"

	"github.com/dylan-jung/server-storage/internal/adapter/blob/blobtest"
)

func TestContract(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	blobtest.Run(t, s)
}

func TestRejectsUnsafeKeys(t *testing.T) {
	s, _ := New(t.TempDir())
	for _, key := range []string{"", "../../etc/passwd", "ab/cd", "ABCDEFGH", "short"} {
		if _, err := s.Put(context.Background(), key, strings.NewReader("x")); err == nil {
			t.Errorf("key %q was accepted", key)
		}
	}
}
