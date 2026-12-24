package usecase

import (
	"context"
	"fmt"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase/port"
)

const shareGrantTTL = 12 * time.Hour

// Shares manages links that let people without an account read one node
// and everything under it.
type Shares struct {
	Shares   port.ShareRepository
	Nodes    port.NodeRepository
	Sessions port.SessionRepository
	Hasher   port.PasswordHasher
	Secrets  port.Secrets
	Clock    port.Clock

	limiter attemptLimiter
}

// NewShare describes a link to create.
type NewShare struct {
	Node domain.NodeID
	// Slug picks a readable address ("docs") instead of a random token.
	Slug string
	// Password is optional.
	Password string
	// TTL of zero means the link never expires.
	TTL time.Duration
}

// Create makes a link.
func (s *Shares) Create(ctx context.Context, p domain.Principal, in NewShare) (ShareInfo, error) {
	node, password, ttl := in.Node, in.Password, in.TTL
	if err := requireWrite(p); err != nil {
		return ShareInfo{}, err
	}
	chain, err := s.Nodes.Chain(ctx, node)
	if err != nil {
		return ShareInfo{}, err
	}
	if domain.InTrash(chain) {
		return ShareInfo{}, fmt.Errorf("%w: trashed items cannot be shared", domain.ErrInvalid)
	}
	if ttl < 0 {
		return ShareInfo{}, fmt.Errorf("%w: expiry must be in the future", domain.ErrInvalid)
	}
	now := s.Clock.Now()
	share := domain.Share{Token: s.Secrets.NewToken(), NodeID: node, CreatedAt: now}
	if in.Slug != "" {
		if share.Token, err = domain.ParseSlug(in.Slug); err != nil {
			return ShareInfo{}, err
		}
	}
	if password != "" {
		if share.PasswordHash, err = s.Hasher.Hash(password); err != nil {
			return ShareInfo{}, err
		}
	}
	if ttl > 0 {
		t := now.Add(ttl)
		share.ExpiresAt = &t
	}
	return ShareInfo{Share: share, Node: chain[0]}, s.Shares.Insert(ctx, share)
}

// ShareInfo is a share with what it points at, for the admin's overview.
type ShareInfo struct {
	Share   domain.Share
	Node    domain.Node
	Expired bool
}

func (s *Shares) List(ctx context.Context, p domain.Principal) ([]ShareInfo, error) {
	if err := requireWrite(p); err != nil {
		return nil, err
	}
	shares, err := s.Shares.List(ctx)
	if err != nil {
		return nil, err
	}
	now := s.Clock.Now()
	out := []ShareInfo{}
	for _, sh := range shares {
		n, err := s.Nodes.Get(ctx, sh.NodeID)
		if err != nil {
			continue
		}
		out = append(out, ShareInfo{Share: sh, Node: n, Expired: sh.Expired(now)})
	}
	return out, nil
}

func (s *Shares) Revoke(ctx context.Context, p domain.Principal, token string) error {
	if err := requireWrite(p); err != nil {
		return err
	}
	return s.Shares.Delete(ctx, token)
}

// live returns a share that exists, has not expired and still points at
// something outside the trash. Everything else is "not found".
func (s *Shares) live(ctx context.Context, token string) (domain.Share, error) {
	share, err := s.Shares.Get(ctx, token)
	if err != nil {
		return domain.Share{}, err
	}
	if share.Expired(s.Clock.Now()) {
		return domain.Share{}, domain.ErrNotFound
	}
	chain, err := s.Nodes.Chain(ctx, share.NodeID)
	if err != nil || domain.InTrash(chain) {
		return domain.Share{}, domain.ErrNotFound
	}
	return share, nil
}

func (s *Shares) unlocked(ctx context.Context, share domain.Share, grant string) bool {
	if !share.Protected() {
		return true
	}
	if grant == "" {
		return false
	}
	sess, err := s.Sessions.Get(ctx, s.Secrets.HashToken(grant))
	return err == nil && sess.Kind == domain.SessionShare &&
		sess.Subject == share.Token && !sess.Expired(s.Clock.Now())
}

// Enter turns a share token (plus the unlock grant, for protected shares)
// into a Principal. A locked share yields ErrPasswordRequired.
func (s *Shares) Enter(ctx context.Context, token, grant string) (domain.Principal, domain.Share, error) {
	share, err := s.live(ctx, token)
	if err != nil {
		return domain.Principal{}, domain.Share{}, err
	}
	if !s.unlocked(ctx, share, grant) {
		return domain.Principal{}, share, domain.ErrPasswordRequired
	}
	return domain.Principal{Kind: domain.PrincipalShareGuest, ShareRoot: share.NodeID}, share, nil
}

// Unlock checks a share's password and returns a grant to present later.
func (s *Shares) Unlock(ctx context.Context, clientKey, token, password string) (string, time.Time, error) {
	now := s.Clock.Now()
	key := clientKey + "|" + token
	if s.limiter.blocked(key, now) {
		return "", time.Time{}, domain.ErrRateLimited
	}
	share, err := s.live(ctx, token)
	if err != nil {
		return "", time.Time{}, err
	}
	if share.Protected() && !s.Hasher.Verify(password, share.PasswordHash) {
		s.limiter.fail(key, now)
		return "", time.Time{}, fmt.Errorf("%w: wrong password", domain.ErrPasswordRequired)
	}
	s.limiter.reset(key)
	grant := s.Secrets.NewToken()
	expires := now.Add(shareGrantTTL)
	err = s.Sessions.Insert(ctx, domain.Session{
		TokenHash: s.Secrets.HashToken(grant),
		Kind:      domain.SessionShare,
		Subject:   share.Token,
		ExpiresAt: expires,
	})
	return grant, expires, err
}

func (s *Shares) CountDownload(ctx context.Context, token string) {
	_ = s.Shares.CountDownload(ctx, token)
}
