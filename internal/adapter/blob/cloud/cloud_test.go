package cloud

import (
	"context"
	"testing"

	"github.com/dylan-jung/cabinet/internal/adapter/blob/blobtest"
)

// The in-memory bucket exercises the same code path every cloud driver uses.
func TestContract(t *testing.T) {
	s, err := Open(context.Background(), "mem://")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	blobtest.Run(t, s)
}
