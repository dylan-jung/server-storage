package domain

import "time"

// A Connection is anything outside that stores or fetches here: a service, a
// script, an agent given a narrow job. It owns a space: a folder of the
// library with a limit of its own, apart from the owner's files. Its tokens
// see nothing outside that space.
type Connection struct {
	ID         string
	Name       string
	Root       NodeID // the folder that is its space
	QuotaBytes int64  // 0 = only the library's own limit applies
	CreatedAt  time.Time
}
