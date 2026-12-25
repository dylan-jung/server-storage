package domain

import "time"

// The states of a ConnectRequest.
const (
	ConnectPending  = "pending"
	ConnectApproved = "approved"
	ConnectDenied   = "denied"
	ConnectClaimed  = "claimed"
)

// A ConnectRequest is a service asking to be connected. Anyone may ask; only
// the owner's approval makes it a connection, and what the owner decides
// replaces what was asked for. The service then collects its token once,
// proving with the claim secret that it is the one that asked.
type ConnectRequest struct {
	ID string
	// Service is the name the asker gave itself. Nothing vouches for it.
	Service   string
	Space     string // the space it would like
	Access    string // the most it would like to do
	ReturnURL string // where to send the person after deciding; may be empty
	// Code is shown by both sides so the person can see that the request in
	// front of them is the one they started.
	Code      string
	ClaimHash string
	From      string // the address the request came from
	State     string
	CreatedAt time.Time
	ExpiresAt time.Time

	// Set at approval.
	SpaceID  string
	Granted  string        // the access level decided
	TokenTTL time.Duration // 0 = the token never expires
}

func (r ConnectRequest) Expired(now time.Time) bool { return !now.Before(r.ExpiresAt) }

// accessRank orders the access levels; each includes those before it.
var accessRank = map[string]int{AccessRead: 1, AccessPublish: 2, AccessIssue: 3, AccessWrite: 4}

// AccessWithin reports whether level is a known access level no greater than most.
func AccessWithin(level, most string) bool {
	return accessRank[level] > 0 && accessRank[level] <= accessRank[most]
}
