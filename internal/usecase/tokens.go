package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

// TokenPrefix makes a leaked token recognisable in logs and secret scanners.
const TokenPrefix = "cab_"

// Tokens manages API tokens: credentials for programs and agents.
type Tokens struct {
	Tokens  port.TokenRepository
	Secrets port.Secrets
	Clock   port.Clock
}

type NewToken struct {
	Name     string
	ReadOnly bool
	Publish  bool // with ReadOnly: may also freeze artifacts
	Issue    bool // with Publish: may also hand out upload tickets
	// IssuePrefix confines the tickets to below this path; empty = anywhere.
	IssuePrefix string
	// Scope confines the whole token to one space.
	Scope domain.NodeID
	TTL   time.Duration // 0 = never expires
	// KeepDays: how long what the token stores is kept; 0 = for good.
	KeepDays int
}

// requireOwner admits whoever acts as the owner: the login, or a master key.
// Connections and their tokens are managed at this level.
func requireOwner(p domain.Principal) error { return requireWrite(p) }

// requireLogin admits the login alone. Master keys are managed here, so that
// a leaked master key cannot be used to mint more of them or outlive its
// revocation.
func requireLogin(p domain.Principal) error {
	if err := requireWrite(p); err != nil {
		return err
	}
	if p.ViaToken {
		return fmt.Errorf("%w: master keys are managed from a login, not with a key", domain.ErrForbidden)
	}
	return nil
}

// Create returns the stored record and the token itself, which is never
// retrievable again.
func (t *Tokens) Create(ctx context.Context, p domain.Principal, in NewToken) (domain.APIToken, string, error) {
	guard := requireOwner
	if in.Scope == "" {
		guard = requireLogin
	}
	if err := guard(p); err != nil {
		return domain.APIToken{}, "", err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 100 {
		return domain.APIToken{}, "", fmt.Errorf("%w: a token needs a name of at most 100 characters", domain.ErrInvalid)
	}
	if in.KeepDays < 0 || in.KeepDays > domain.MaxKeepDays {
		return domain.APIToken{}, "", fmt.Errorf("%w: keeping is a number of days from 0 (for good) to %d", domain.ErrInvalid, domain.MaxKeepDays)
	}
	if in.TTL < 0 {
		return domain.APIToken{}, "", fmt.Errorf("%w: expiry is in the past", domain.ErrInvalid)
	}
	secret := TokenPrefix + t.Secrets.NewToken()
	now := t.Clock.Now()
	rec := domain.APIToken{
		ID:        t.Secrets.NewID(),
		Name:      name,
		TokenHash: t.Secrets.HashToken(secret),
		ReadOnly:  in.ReadOnly,
		Scope:     in.Scope,
		Publish:   in.ReadOnly && in.Publish,
		Issue:     in.ReadOnly && in.Publish && in.Issue,
		CreatedAt: now,
		KeepDays:  in.KeepDays,
	}
	// A confined token carries its space's path whether or not it issues
	// tickets: that is also what keeps its tickets inside the space.
	if rec.Issue || rec.Scope != "" {
		var parts []string
		for _, part := range strings.Split(in.IssuePrefix, "/") {
			if part == "" {
				continue
			}
			if _, err := domain.ParseName(part); err != nil {
				return domain.APIToken{}, "", fmt.Errorf("%w: the folder for uploads is not a valid path", domain.ErrInvalid)
			}
			parts = append(parts, part)
		}
		rec.IssuePrefix = strings.Join(parts, "/")
	}
	if in.TTL > 0 {
		at := now.Add(in.TTL)
		rec.ExpiresAt = &at
	}
	if err := t.Tokens.Insert(ctx, rec); err != nil {
		return domain.APIToken{}, "", err
	}
	return rec, secret, nil
}

// Expired reports whether a token has run out, by this use case's clock.
func (t *Tokens) Expired(rec domain.APIToken) bool { return rec.Expired(t.Clock.Now()) }

// List returns the master keys: the tokens confined to no connection.
func (t *Tokens) List(ctx context.Context, p domain.Principal) ([]domain.APIToken, error) {
	if err := requireLogin(p); err != nil {
		return nil, err
	}
	all, err := t.Tokens.List(ctx)
	if err != nil {
		return nil, err
	}
	// Tokens of a service space are listed with that space, not here.
	out := []domain.APIToken{}
	for _, rec := range all {
		if rec.Scope == "" {
			out = append(out, rec)
		}
	}
	return out, nil
}

func (t *Tokens) Revoke(ctx context.Context, p domain.Principal, id string) error {
	if err := requireOwner(p); err != nil {
		return err
	}
	all, err := t.Tokens.List(ctx)
	if err != nil {
		return err
	}
	for _, rec := range all {
		if rec.ID == id && rec.Scope == "" {
			if err := requireLogin(p); err != nil {
				return err
			}
		}
	}
	return t.Tokens.Delete(ctx, id)
}

// Authenticate turns a bearer token into a principal; anything wrong with it
// yields the anonymous one.
func (t *Tokens) Authenticate(ctx context.Context, secret string) domain.Principal {
	if !strings.HasPrefix(secret, TokenPrefix) {
		return domain.Anonymous()
	}
	rec, err := t.Tokens.ByHash(ctx, t.Secrets.HashToken(secret))
	now := t.Clock.Now()
	if err != nil || rec.Expired(now) {
		return domain.Anonymous()
	}
	// Last use is a convenience for spotting stale tokens: once a minute is
	// plenty, and a failure to record it must not fail the request.
	if rec.LastUsedAt == nil || now.Sub(*rec.LastUsedAt) > time.Minute {
		_ = t.Tokens.Touch(ctx, rec.ID, now)
	}
	return domain.Principal{Kind: domain.PrincipalAdmin, UserID: "token:" + rec.ID, ViaToken: true, ReadOnly: rec.ReadOnly, Publish: rec.Publish, Issue: rec.Issue, IssuePrefix: rec.IssuePrefix, Scope: rec.Scope, Label: rec.Name, ExpiresAt: rec.ExpiresAt, TokenID: rec.ID, KeepDays: rec.KeepDays}
}
