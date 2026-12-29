// Package port declares what the use cases need from the outside world.
// Adapters implement these; use cases never import an adapter.
package port

import (
	"context"
	"io"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

// BlobStore keeps file contents under opaque keys. It is deliberately the
// smallest set every backend (local disk, S3, GCS, Azure) can honour:
// no paths, no rename, content only as streams.
type BlobStore interface {
	// Put stores the stream under key, replacing any previous content, and
	// returns the number of bytes written. A failed Put leaves nothing behind.
	Put(ctx context.Context, key string, r io.Reader) (int64, error)
	// Get opens length bytes starting at offset. length < 0 means "to the end".
	// A missing key is domain.ErrNotFound.
	Get(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	// Delete removes the key. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// Stat returns the stored size, or domain.ErrNotFound.
	Stat(ctx context.Context, key string) (int64, error)
	// List calls fn for every stored key.
	List(ctx context.Context, fn func(key string, size int64) error) error
}

type NodeRepository interface {
	Get(ctx context.Context, id domain.NodeID) (domain.Node, error)
	// Chain returns the node followed by its ancestors up to the root.
	Chain(ctx context.Context, id domain.NodeID) ([]domain.Node, error)
	// Children lists the non-trashed children of a folder, folders first.
	Children(ctx context.Context, parent domain.NodeID) ([]domain.Node, error)
	// FindChild looks up a non-trashed child by name.
	FindChild(ctx context.Context, parent domain.NodeID, name domain.Name) (domain.Node, error)
	// Insert fails with domain.ErrConflict when the name is taken.
	Insert(ctx context.Context, n domain.Node) error
	// Update writes every mutable field; domain.ErrConflict on a name clash.
	Update(ctx context.Context, n domain.Node) error
	// Subtree returns the node and everything under it, trashed or not.
	Subtree(ctx context.Context, id domain.NodeID) ([]domain.Node, error)
	// Delete removes the node and its whole subtree.
	Delete(ctx context.Context, id domain.NodeID) error
	// Trashed lists nodes that were trashed directly (not their descendants).
	Trashed(ctx context.Context) ([]domain.Node, error)
	// Search finds non-trashed nodes whose name contains the query.
	Search(ctx context.Context, query string, limit int) ([]domain.Node, error)
	// Usage reports the number of files and their total size.
	Usage(ctx context.Context) (files int64, bytes int64, err error)
}

type UserRepository interface {
	Count(ctx context.Context) (int, error)
	Insert(ctx context.Context, u domain.User) error
	ByUsername(ctx context.Context, username string) (domain.User, error)
	SetPassword(ctx context.Context, id, passwordHash string) error
	// Owner returns the account that owns the library: the first one made.
	Owner(ctx context.Context) (domain.User, error)
	SetSubject(ctx context.Context, id, subject string) error
}

// SignIn is a service outside this program that tells us who a person is.
type SignIn interface {
	AuthorizeURL(ctx context.Context, redirectURI, state, nonce, challenge string) (string, error)
	Exchange(ctx context.Context, code, verifier, redirectURI, nonce string) (domain.Identity, error)
	LogoutURL(ctx context.Context, returnTo string) string
}

type SessionRepository interface {
	Insert(ctx context.Context, s domain.Session) error
	Get(ctx context.Context, tokenHash string) (domain.Session, error)
	Delete(ctx context.Context, tokenHash string) error
	DeleteExpired(ctx context.Context, now time.Time) error
	// DeleteBySubject ends every session of one user (or one share).
	DeleteBySubject(ctx context.Context, subject string) error
}

type ShareRepository interface {
	Insert(ctx context.Context, s domain.Share) error
	Get(ctx context.Context, token string) (domain.Share, error)
	List(ctx context.Context) ([]domain.Share, error)
	Delete(ctx context.Context, token string) error
	CountDownload(ctx context.Context, token string) error
}

type PasswordHasher interface {
	Hash(password string) (string, error)
	Verify(password, hash string) bool
}

// Secrets produces unguessable values.
type Secrets interface {
	// NewID returns a short unique id, safe in URLs and as a blob key.
	NewID() string
	// NewToken returns a long random bearer token.
	NewToken() string
	// HashToken is a fast one-way hash for storing tokens.
	HashToken(token string) string
}

type Clock interface {
	Now() time.Time
}

type TokenRepository interface {
	Insert(ctx context.Context, t domain.APIToken) error
	ByHash(ctx context.Context, tokenHash string) (domain.APIToken, error)
	List(ctx context.Context) ([]domain.APIToken, error)
	Delete(ctx context.Context, id string) error
	Touch(ctx context.Context, id string, at time.Time) error
}

type ConnectRequestRepository interface {
	Insert(ctx context.Context, r domain.ConnectRequest) error
	Get(ctx context.Context, id string) (domain.ConnectRequest, error)
	// Decide moves a pending request to approved or denied, storing what was
	// decided; domain.ErrConflict if it is no longer pending.
	Decide(ctx context.Context, r domain.ConnectRequest) error
	// Claim moves an approved request to claimed; domain.ErrGone if another
	// claim got there first.
	Claim(ctx context.Context, id string) error
	// Open counts the pending requests that have not run out: all of them,
	// and those from one address.
	Open(ctx context.Context, from string, now time.Time) (all, same int, err error)
	DeleteBefore(ctx context.Context, t time.Time) error
}

type ArtifactRepository interface {
	// Insert stores a artifact with its files; domain.ErrConflict when a live
	// artifact already has the same digest.
	Insert(ctx context.Context, b domain.Artifact, files []domain.ArtifactFile) error
	// Get returns the artifact, deleted or not; domain.ErrNotFound if it never existed.
	Get(ctx context.Context, id string) (domain.Artifact, error)
	// ByDigest finds the live artifact with this digest.
	ByDigest(ctx context.Context, digest string) (domain.Artifact, error)
	File(ctx context.Context, id, path string) (domain.ArtifactFile, error)
	SetContext(ctx context.Context, id string, c []domain.Belonging) error
	// Outstayed lists live artifacts whose keeping ran out before the time.
	Outstayed(ctx context.Context, before time.Time) ([]domain.Artifact, error)
	// ByNodes returns the live artifacts frozen from any of these nodes.
	ByNodes(ctx context.Context, nodes []domain.NodeID) ([]domain.Artifact, error)
	// List returns the live artifacts, newest first.
	List(ctx context.Context) ([]domain.Artifact, error)
	// Delete marks the artifact deleted, lets go of its files and returns the
	// blob keys they held.
	Delete(ctx context.Context, id string, at time.Time) ([]string, error)
}

// BlobRefs answers whether any file or artifact still points at a blob. Blobs
// are shared between the library and artifacts, so nothing deletes one
// without asking.
type BlobRefs interface {
	InUse(ctx context.Context, key string) (bool, error)
}

type TicketRepository interface {
	Insert(ctx context.Context, t domain.UploadTicket) error
	ByHash(ctx context.Context, ticketHash string) (domain.UploadTicket, error)
	// AddFile counts one more file; domain.ErrTooLarge once limit is reached.
	AddFile(ctx context.Context, id string, limit int) error
	Finish(ctx context.Context, id string, at time.Time) error
	// Abandoned lists unfinished tickets that expired before the given time.
	Abandoned(ctx context.Context, before time.Time) ([]domain.UploadTicket, error)
	Delete(ctx context.Context, id string) error
}

type ConnectionRepository interface {
	// Insert fails with domain.ErrConflict when the name or folder is taken.
	Insert(ctx context.Context, s domain.Connection) error
	List(ctx context.Context) ([]domain.Connection, error)
	SetQuota(ctx context.Context, id string, bytes int64) error
}
