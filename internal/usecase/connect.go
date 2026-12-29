package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

const (
	connectTTL = 10 * time.Minute
	// Anyone may ask, so the number of requests waiting is bounded: in all,
	// and from one address.
	connectOpenMax     = 50
	connectOpenPerFrom = 5
)

// Connect lets a service ask to be connected and the owner approve it once,
// so that no person carries a token from one place to the other. The token
// is made only when the service collects it, and is handed over once.
type Connect struct {
	Requests    port.ConnectRequestRepository
	Connections *Connections
	Secrets     port.Secrets
	Clock       port.Clock
}

// connector is who makes the space and the token once the owner has approved.
var connector = domain.Principal{Kind: domain.PrincipalAdmin, UserID: "connect"}

type ConnectAsk struct {
	Service, Space, Access, From string
	// ReturnURL is an address the adapter has already found acceptable.
	ReturnURL string
}

// Ask records a request and returns it with the claim secret, which only the
// asker ever holds.
func (c *Connect) Ask(ctx context.Context, in ConnectAsk) (domain.ConnectRequest, string, error) {
	service := strings.TrimSpace(in.Service)
	if service == "" || len(service) > 60 {
		return domain.ConnectRequest{}, "", fmt.Errorf("%w: service is a name of at most 60 characters", domain.ErrInvalid)
	}
	space := strings.TrimSpace(in.Space)
	if space == "" {
		space = service
	}
	name, err := domain.ParseName(space)
	if err != nil {
		return domain.ConnectRequest{}, "", err
	}
	access := in.Access
	if access == "" {
		access = domain.AccessIssue
	}
	if !domain.AccessWithin(access, domain.AccessWrite) {
		return domain.ConnectRequest{}, "", fmt.Errorf(`%w: access must be "read", "publish", "issue" or "write"`, domain.ErrInvalid)
	}
	now := c.Clock.Now()
	_ = c.Requests.DeleteBefore(ctx, now.Add(-24*time.Hour))
	all, same, err := c.Requests.Open(ctx, in.From, now)
	if err != nil {
		return domain.ConnectRequest{}, "", err
	}
	if all >= connectOpenMax || same >= connectOpenPerFrom {
		return domain.ConnectRequest{}, "", fmt.Errorf("%w: too many connection requests are waiting", domain.ErrRateLimited)
	}
	secret := c.Secrets.NewToken()
	code := strings.ToUpper(c.Secrets.NewID()[:8])
	req := domain.ConnectRequest{
		ID: c.Secrets.NewID(), Service: service, Space: name.String(), Access: access, ReturnURL: in.ReturnURL,
		Code: code[:4] + "-" + code[4:], ClaimHash: c.Secrets.HashToken(secret), From: in.From,
		State: domain.ConnectPending, CreatedAt: now, ExpiresAt: now.Add(connectTTL),
	}
	return req, secret, c.Requests.Insert(ctx, req)
}

// ConnectView is what the owner is shown before deciding.
type ConnectView struct {
	domain.ConnectRequest
	// SpaceExists tells whether approving adds a token to a space that is
	// already there or makes a new one.
	SpaceExists bool
}

func (c *Connect) Show(ctx context.Context, p domain.Principal, id string) (ConnectView, error) {
	if err := requireOwner(p); err != nil {
		return ConnectView{}, err
	}
	req, err := c.Requests.Get(ctx, id)
	if err != nil {
		return ConnectView{}, err
	}
	if req.State == domain.ConnectPending && req.Expired(c.Clock.Now()) {
		return ConnectView{}, domain.ErrGone
	}
	_, found, err := c.spaceNamed(ctx, req.Space)
	return ConnectView{ConnectRequest: req, SpaceExists: found}, err
}

func (c *Connect) spaceNamed(ctx context.Context, name string) (domain.Connection, bool, error) {
	spaces, err := c.Connections.Connections.List(ctx)
	if err != nil {
		return domain.Connection{}, false, err
	}
	for _, s := range spaces {
		if s.Name == name {
			return s, true, nil
		}
	}
	return domain.Connection{}, false, nil
}

// ConnectGrant is what the owner decided. It replaces what was asked for.
type ConnectGrant struct {
	Space      string
	QuotaBytes int64 // used only when the space is made now
	Access     string
	TokenTTL   time.Duration
}

// Approve makes the space if it is not there yet and records the decision.
// The token itself is made when the service collects it.
func (c *Connect) Approve(ctx context.Context, p domain.Principal, id string, g ConnectGrant) (domain.ConnectRequest, error) {
	req, err := c.pending(ctx, p, id)
	if err != nil {
		return domain.ConnectRequest{}, err
	}
	if g.Access == "" {
		g.Access = req.Access
	}
	if !domain.AccessWithin(g.Access, req.Access) {
		return domain.ConnectRequest{}, fmt.Errorf("%w: a request can be granted less than it asked for, not more", domain.ErrInvalid)
	}
	if g.TokenTTL < 0 {
		return domain.ConnectRequest{}, fmt.Errorf("%w: expiry is in the past", domain.ErrInvalid)
	}
	if strings.TrimSpace(g.Space) == "" {
		g.Space = req.Space
	}
	name, err := domain.ParseName(strings.TrimSpace(g.Space))
	if err != nil {
		return domain.ConnectRequest{}, err
	}
	space, found, err := c.spaceNamed(ctx, name.String())
	if err != nil {
		return domain.ConnectRequest{}, err
	}
	if !found {
		if space, err = c.Connections.Create(ctx, p, name.String(), g.QuotaBytes); err != nil {
			return domain.ConnectRequest{}, err
		}
	}
	req.State, req.SpaceID, req.Granted, req.TokenTTL = domain.ConnectApproved, space.ID, g.Access, g.TokenTTL
	return req, c.Requests.Decide(ctx, req)
}

func (c *Connect) Deny(ctx context.Context, p domain.Principal, id string) (domain.ConnectRequest, error) {
	req, err := c.pending(ctx, p, id)
	if err != nil {
		return domain.ConnectRequest{}, err
	}
	req.State = domain.ConnectDenied
	return req, c.Requests.Decide(ctx, req)
}

func (c *Connect) pending(ctx context.Context, p domain.Principal, id string) (domain.ConnectRequest, error) {
	if err := requireOwner(p); err != nil {
		return domain.ConnectRequest{}, err
	}
	req, err := c.Requests.Get(ctx, id)
	switch {
	case err != nil:
		return domain.ConnectRequest{}, err
	case req.State != domain.ConnectPending:
		return domain.ConnectRequest{}, fmt.Errorf("%w: this request has already been decided", domain.ErrConflict)
	case req.Expired(c.Clock.Now()):
		return domain.ConnectRequest{}, domain.ErrGone
	}
	return req, nil
}

// Claimed is what the service gets, once: the token and what was actually
// decided, which is what it must go by.
type Claimed struct {
	Token string
	Space domain.Connection
	Rec   domain.APIToken
}

// Claim hands the token over. pending is true while the owner has not
// decided. A wrong secret looks the same as a request that never existed.
func (c *Connect) Claim(ctx context.Context, id, secret string) (out Claimed, pending bool, err error) {
	req, err := c.Requests.Get(ctx, id)
	if err != nil || req.ClaimHash != c.Secrets.HashToken(secret) {
		return Claimed{}, false, domain.ErrNotFound
	}
	switch {
	case req.State == domain.ConnectDenied:
		return Claimed{}, false, fmt.Errorf("%w: the owner declined this connection", domain.ErrForbidden)
	case req.State == domain.ConnectClaimed, req.Expired(c.Clock.Now()):
		return Claimed{}, false, domain.ErrGone
	case req.State == domain.ConnectPending:
		return Claimed{}, true, nil
	}
	// Mark it collected first: of two claims at once, one gets the token.
	if err := c.Requests.Claim(ctx, id); err != nil {
		return Claimed{}, false, err
	}
	space, err := c.Connections.byID(ctx, req.SpaceID)
	if err != nil {
		return Claimed{}, false, err
	}
	rec, token, err := c.Connections.NewToken(ctx, connector, space.ID, req.Service, req.Granted, req.TokenTTL, 0)
	if err != nil {
		return Claimed{}, false, err
	}
	return Claimed{Token: token, Space: space, Rec: rec}, false, nil
}
