package usecase

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

const (
	TicketPrefix     = "cabu_"
	DefaultTicketTTL = 10 * time.Minute
	MaxTicketTTL     = time.Hour
	MaxTicketFiles   = 2000
)

// Uploads hands out tickets: short-lived permissions to add new files to
// one new folder and freeze them into a artifact, and nothing else. A ticket
// lets a program upload without holding a lasting credential.
type Uploads struct {
	Library   *Library
	Artifacts *Artifacts
	Tickets   port.TicketRepository
	Secrets   port.Secrets
	Clock     port.Clock
}

// system acts for a ticket holder. Every use below is confined to the
// ticket's own folder.
var system = domain.Principal{Kind: domain.PrincipalAdmin, UserID: "ticket"}

// Issue makes the folder at path, which must not exist yet, and returns a
// ticket for it together with the secret that proves holding it.
func (u *Uploads) Issue(ctx context.Context, p domain.Principal, path []string, ttl time.Duration) (domain.UploadTicket, string, error) {
	if len(path) == 0 {
		return domain.UploadTicket{}, "", fmt.Errorf("%w: an upload needs a folder of its own, like project/experiment/run", domain.ErrInvalid)
	}
	if !domain.CanIssue(p, path) {
		if p.Kind == domain.PrincipalAnonymous {
			return domain.UploadTicket{}, "", domain.ErrUnauthenticated
		}
		why := "this token may not hand out uploads"
		if p.Issue {
			why = fmt.Sprintf("this token may only hand out uploads below %q", p.IssuePrefix)
		}
		return domain.UploadTicket{}, "", fmt.Errorf("%w: %s", domain.ErrForbidden, why)
	}
	switch {
	case ttl == 0:
		ttl = DefaultTicketTTL
	case ttl < 0 || ttl > MaxTicketTTL:
		return domain.UploadTicket{}, "", fmt.Errorf("%w: an upload may stay open for at most %s", domain.ErrInvalid, MaxTicketTTL)
	}
	// A ticket ends in an artifact, and those are made only inside a space.
	top, err := u.Library.Resolve(ctx, system, domain.RootID, path[:1])
	if errors.Is(err, domain.ErrNotFound) || (err == nil && len(path) < 2) {
		return domain.UploadTicket{}, "", ErrOutsideSpace
	}
	if err != nil {
		return domain.UploadTicket{}, "", err
	}
	conns, err := u.Artifacts.Connections.List(ctx)
	if err != nil {
		return domain.UploadTicket{}, "", err
	}
	inside := false
	for _, c := range conns {
		inside = inside || c.Root == top
	}
	if !inside {
		return domain.UploadTicket{}, "", ErrOutsideSpace
	}
	// A ticket ends in a public artifact of everything in its folder, so the
	// folder must start empty: otherwise it could publish files it never sent.
	parent, err := u.Library.EnsureFolders(ctx, system, domain.RootID, path[:len(path)-1])
	if err != nil {
		return domain.UploadTicket{}, "", err
	}
	folder, err := u.Library.CreateFolder(ctx, system, parent, path[len(path)-1])
	if errors.Is(err, domain.ErrConflict) {
		return domain.UploadTicket{}, "", fmt.Errorf("%w: %s already exists; an upload needs a new folder", domain.ErrConflict, strings.Join(path, "/"))
	}
	if err != nil {
		return domain.UploadTicket{}, "", err
	}
	secret := TicketPrefix + u.Secrets.NewToken()
	now := u.Clock.Now()
	t := domain.UploadTicket{
		ID: u.Secrets.NewID(), TicketHash: u.Secrets.HashToken(secret), Folder: folder.ID,
		Path: strings.Join(path, "/"), CreatedAt: now, ExpiresAt: now.Add(ttl), IssuedBy: p.Storer(), KeepDays: p.KeepDays,
	}
	if err := u.Tickets.Insert(ctx, t); err != nil {
		return domain.UploadTicket{}, "", err
	}
	return t, secret, nil
}

// open finds a ticket that can still be used. A wrong, expired and used
// ticket all look the same from outside.
func (u *Uploads) open(ctx context.Context, secret string) (domain.UploadTicket, error) {
	t, err := u.Tickets.ByHash(ctx, u.Secrets.HashToken(secret))
	if err != nil || t.FinishedAt != nil || !u.Clock.Now().Before(t.ExpiresAt) {
		return domain.UploadTicket{}, fmt.Errorf("%w: this upload is not open (wrong, expired or already finished)", domain.ErrNotFound)
	}
	return t, nil
}

// Put adds one new file below the ticket's folder. It never replaces.
func (u *Uploads) Put(ctx context.Context, secret string, path []string, content io.Reader) (domain.Node, error) {
	t, err := u.open(ctx, secret)
	if err != nil {
		return domain.Node{}, err
	}
	if len(path) == 0 {
		return domain.Node{}, fmt.Errorf("%w: the path needs a file name", domain.ErrInvalid)
	}
	if err := u.Tickets.AddFile(ctx, t.ID, MaxTicketFiles); err != nil {
		return domain.Node{}, err
	}
	parent, err := u.Library.EnsureFolders(ctx, system, t.Folder, path[:len(path)-1])
	if err != nil {
		return domain.Node{}, err
	}
	return u.Library.Upload(ctx, system, UploadInput{
		Parent: parent, Name: path[len(path)-1], Content: content, OnConflict: ConflictError,
	})
}

// Finish freezes what was uploaded and closes the ticket.
func (u *Uploads) Finish(ctx context.Context, secret, title string, belongs []domain.Belonging) (domain.Artifact, error) {
	t, err := u.open(ctx, secret)
	if err != nil {
		return domain.Artifact{}, err
	}
	b, _, err := u.Artifacts.Freeze(ctx, system, NewArtifact{Path: strings.Split(t.Path, "/"), Title: title, Context: belongs, StoredBy: &t.IssuedBy, KeepDays: t.KeepDays})
	if err != nil {
		return domain.Artifact{}, err
	}
	return b, u.Tickets.Finish(ctx, t.ID, u.Clock.Now())
}

// Sweep trashes the folders of tickets that expired without finishing.
func (u *Uploads) Sweep(ctx context.Context) (int, error) {
	old, err := u.Tickets.Abandoned(ctx, u.Clock.Now())
	if err != nil {
		return 0, err
	}
	for _, t := range old {
		if err := u.Library.Trash(ctx, system, []domain.NodeID{t.Folder}); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return 0, err
		}
		if err := u.Tickets.Delete(ctx, t.ID); err != nil {
			return 0, err
		}
	}
	return len(old), nil
}
