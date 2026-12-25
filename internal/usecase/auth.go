// Package usecase holds the application's actions. Each takes the acting
// Principal and decides, with the domain policy, whether it may proceed.
// Nothing here knows about HTTP, SQL or any storage SDK.
package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

const (
	adminSessionTTL = 30 * 24 * time.Hour
	minPasswordLen  = 8
)

type Auth struct {
	Users    port.UserRepository
	Sessions port.SessionRepository
	Hasher   port.PasswordHasher
	Secrets  port.Secrets
	Clock    port.Clock

	// OwnerEmail, when set, means people sign in through a sign-in service
	// and the password login is off. Only the account with this verified
	// address is the owner; once it has signed in, only that same account.
	OwnerEmail string

	limiter attemptLimiter
}

// External reports whether signing in happens at a sign-in service.
func (a *Auth) External() bool { return a.OwnerEmail != "" }

var errPasswordOff = fmt.Errorf("%w: this server signs people in through its sign-in service", domain.ErrForbidden)

// LoginIdentity opens a session for the owner as named by the sign-in
// service. Anyone else is refused.
func (a *Auth) LoginIdentity(ctx context.Context, id domain.Identity) (string, time.Time, error) {
	notOwner := fmt.Errorf("%w: this account is not the owner of this cabinet", domain.ErrForbidden)
	if !a.External() || id.Subject == "" {
		return "", time.Time{}, notOwner
	}
	now := a.Clock.Now()
	user, err := a.Users.Owner(ctx)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		// A fresh install: the configured address makes the owner account.
		if id.Email != strings.ToLower(a.OwnerEmail) {
			return "", time.Time{}, notOwner
		}
		user = domain.User{ID: a.Secrets.NewID(), Username: id.Email, Subject: id.Subject, CreatedAt: now}
		if err := a.Users.Insert(ctx, user); err != nil {
			return "", time.Time{}, err
		}
	case err != nil:
		return "", time.Time{}, err
	case user.Subject == "":
		// The first sign-in ties the account to the one at the service.
		if id.Email != strings.ToLower(a.OwnerEmail) {
			return "", time.Time{}, notOwner
		}
		if err := a.Users.SetSubject(ctx, user.ID, id.Subject); err != nil {
			return "", time.Time{}, err
		}
	case user.Subject != id.Subject:
		// The address alone is not enough afterwards: it may have changed hands.
		return "", time.Time{}, notOwner
	}
	return a.open(ctx, user.ID, now)
}

func (a *Auth) open(ctx context.Context, userID string, now time.Time) (string, time.Time, error) {
	_ = a.Sessions.DeleteExpired(ctx, now)
	token := a.Secrets.NewToken()
	expires := now.Add(adminSessionTTL)
	err := a.Sessions.Insert(ctx, domain.Session{
		TokenHash: a.Secrets.HashToken(token),
		Kind:      domain.SessionAdmin,
		Subject:   userID,
		ExpiresAt: expires,
	})
	return token, expires, err
}

// SetupRequired is true until the first (admin) account exists.
func (a *Auth) SetupRequired(ctx context.Context) (bool, error) {
	if a.External() {
		return false, nil
	}
	n, err := a.Users.Count(ctx)
	return n == 0, err
}

// Setup creates the admin account. It only works once.
func (a *Auth) Setup(ctx context.Context, username, password string) error {
	if a.External() {
		return errPasswordOff
	}
	needed, err := a.SetupRequired(ctx)
	if err != nil {
		return err
	}
	if !needed {
		return fmt.Errorf("%w: setup is already done", domain.ErrForbidden)
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return fmt.Errorf("%w: username is empty", domain.ErrInvalid)
	}
	if len(password) < minPasswordLen {
		return fmt.Errorf("%w: password must be at least %d characters", domain.ErrInvalid, minPasswordLen)
	}
	hash, err := a.Hasher.Hash(password)
	if err != nil {
		return err
	}
	return a.Users.Insert(ctx, domain.User{
		ID:           a.Secrets.NewID(),
		Username:     username,
		PasswordHash: hash,
		CreatedAt:    a.Clock.Now(),
	})
}

// Login checks the credentials and returns a session token. clientKey
// identifies the caller (its address) for rate limiting.
// Provision makes the configured account match the deployment's settings:
// it creates the account on a fresh install, and afterwards applies a changed
// password, which also signs that account out everywhere. It reports what it
// did: "created", "updated" or "".
func (a *Auth) Provision(ctx context.Context, username, password string) (string, error) {
	err := a.Setup(ctx, username, password)
	if err == nil {
		return "created", nil
	}
	if !errors.Is(err, domain.ErrForbidden) {
		return "", err
	}
	user, err := a.Users.ByUsername(ctx, strings.TrimSpace(username))
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil // set up under another name; leave it alone
	}
	if err != nil {
		return "", err
	}
	if a.Hasher.Verify(password, user.PasswordHash) {
		return "", nil
	}
	if len(password) < minPasswordLen {
		return "", fmt.Errorf("%w: password must be at least %d characters", domain.ErrInvalid, minPasswordLen)
	}
	hash, err := a.Hasher.Hash(password)
	if err != nil {
		return "", err
	}
	if err := a.Users.SetPassword(ctx, user.ID, hash); err != nil {
		return "", err
	}
	return "updated", a.Sessions.DeleteBySubject(ctx, user.ID)
}

func (a *Auth) Login(ctx context.Context, clientKey, username, password string) (string, time.Time, error) {
	if a.External() {
		return "", time.Time{}, errPasswordOff
	}
	now := a.Clock.Now()
	if a.limiter.blocked(clientKey, now) {
		return "", time.Time{}, domain.ErrRateLimited
	}
	user, err := a.Users.ByUsername(ctx, strings.TrimSpace(username))
	// Verify even when the user is unknown so timing does not reveal it.
	ok := a.Hasher.Verify(password, user.PasswordHash)
	if err != nil || !ok {
		a.limiter.fail(clientKey, now)
		return "", time.Time{}, fmt.Errorf("%w: wrong username or password", domain.ErrUnauthenticated)
	}
	a.limiter.reset(clientKey)

	return a.open(ctx, user.ID, now)
}

func (a *Auth) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	return a.Sessions.Delete(ctx, a.Secrets.HashToken(token))
}

// Authenticate turns a session token into a Principal. Anything that is not
// a live admin session is anonymous.
func (a *Auth) Authenticate(ctx context.Context, token string) domain.Principal {
	if token == "" {
		return domain.Anonymous()
	}
	s, err := a.Sessions.Get(ctx, a.Secrets.HashToken(token))
	if err != nil || s.Kind != domain.SessionAdmin || s.Expired(a.Clock.Now()) {
		return domain.Anonymous()
	}
	return domain.Principal{Kind: domain.PrincipalAdmin, UserID: s.Subject}
}
