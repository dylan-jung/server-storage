package domain

import (
	"fmt"
	"time"
)

// Identity is who a sign-in service says a person is.
type Identity struct {
	Subject  string // the service's own id for the account; never changes
	Email    string // a verified address, lower case
	AuthTime time.Time
}

type User struct {
	ID           string
	Username     string
	PasswordHash string
	// Subject ties the account to one account at the sign-in service.
	Subject   string
	CreatedAt time.Time
}

type SessionKind string

const (
	SessionAdmin SessionKind = "admin"
	// SessionShare is proof that a password-protected share was unlocked.
	SessionShare SessionKind = "share"
)

// Session is stored by the hash of its token, so a leaked database does not
// leak usable logins.
type Session struct {
	TokenHash string
	Kind      SessionKind
	Subject   string // user id, or share token
	ExpiresAt time.Time
}

func (s Session) Expired(now time.Time) bool { return !now.Before(s.ExpiresAt) }

// Share is a link that grants read access to one node and everything
// under it.
type Share struct {
	Token        string
	NodeID       NodeID
	PasswordHash string
	ExpiresAt    *time.Time
	CreatedAt    time.Time
	Downloads    int64
}

// ParseSlug validates a hand-picked share address such as "docs". A slug is
// guessable on purpose: use one only for things meant to be found.
func ParseSlug(raw string) (string, error) {
	if len(raw) < 3 || len(raw) > 64 {
		return "", fmt.Errorf("%w: a custom address needs 3 to 64 characters", ErrInvalid)
	}
	for i, r := range raw {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' && i > 0
		if !ok {
			return "", fmt.Errorf("%w: a custom address may use lowercase letters, digits and dashes", ErrInvalid)
		}
	}
	return raw, nil
}

func (s Share) Protected() bool { return s.PasswordHash != "" }

func (s Share) Expired(now time.Time) bool {
	return s.ExpiresAt != nil && !now.Before(*s.ExpiresAt)
}

// APIToken lets a program act as the account without a login. Only its hash
// is stored; the token itself is shown once, when it is made.
type APIToken struct {
	ID        string
	Name      string
	TokenHash string
	ReadOnly  bool
	// Publish: a read-only token that may also freeze artifacts.
	Publish bool
	// Issue: may also hand out upload tickets, only below IssuePrefix when set.
	Issue       bool
	IssuePrefix string
	// Scope, when set, is the folder of the one service space this token
	// works in: it sees and touches nothing outside it.
	Scope      NodeID
	CreatedAt  time.Time
	ExpiresAt  *time.Time
	LastUsedAt *time.Time
	// KeepDays is how long what this key stores is kept; 0 keeps it for good.
	KeepDays int
}

// MaxKeepDays bounds KeepDays.
const MaxKeepDays = 3650

func (t APIToken) Expired(now time.Time) bool {
	return t.ExpiresAt != nil && !now.Before(*t.ExpiresAt)
}

// An UploadTicket lets whoever holds it add new files below one folder and
// freeze them once. It can read nothing and change nothing that exists.
type UploadTicket struct {
	ID         string
	TicketHash string
	Folder     NodeID // made for this ticket, empty at the start
	Path       string
	Files      int
	CreatedAt  time.Time
	ExpiresAt  time.Time
	FinishedAt *time.Time
	// IssuedBy is the key that handed the ticket out, and KeepDays what
	// that key said then about keeping.
	IssuedBy Storer
	KeepDays int
}
