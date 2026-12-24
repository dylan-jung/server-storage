package domain

import "time"

// A Space is the part of the library one connected service fills. It is a
// folder like any other, with a limit of its own; what the service puts in
// it stays apart from the owner's own files.
type Space struct {
	ID         string
	Name       string
	Root       NodeID
	QuotaBytes int64 // 0 = only the library's own limit applies
	CreatedAt  time.Time
}
