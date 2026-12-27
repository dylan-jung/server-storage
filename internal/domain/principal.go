package domain

import "time"

type PrincipalKind int

const (
	PrincipalAnonymous PrincipalKind = iota
	PrincipalAdmin
	// PrincipalShareGuest holds a valid (unexpired, unlocked) share link.
	PrincipalShareGuest
)

// Principal is whoever a request acts as. Adapters only establish it;
// whether it may do something is decided by the policy in this package.
type Principal struct {
	Kind      PrincipalKind
	UserID    string
	ShareRoot NodeID // for share guests: the shared node
	// ViaToken marks a request made with an API token rather than a login.
	// Such a request cannot manage tokens, and ReadOnly bars every change.
	ViaToken bool
	ReadOnly bool
	// Publish lets a read-only caller freeze what it can read into artifacts.
	Publish bool
	// Issue lets the caller hand out upload tickets, below IssuePrefix when
	// that is set.
	Issue       bool
	IssuePrefix string
	// Scope confines a token to one folder and what lies below it.
	Scope NodeID
	// Label names the token in use, for the caller's own information.
	// ExpiresAt is when the token behind this principal runs out, if it does.
	ExpiresAt *time.Time
	Label     string
}

func Anonymous() Principal { return Principal{Kind: PrincipalAnonymous} }

func (p Principal) IsAdmin() bool { return p.Kind == PrincipalAdmin }
