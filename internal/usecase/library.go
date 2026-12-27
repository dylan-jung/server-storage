package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"path"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

// Library is everything that can be done with the file tree.
type Library struct {
	// Connections, when set, gives connected services limits of their own.
	Connections port.ConnectionRepository
	// Refs, when set, protects blobs that artifacts still hold.
	Refs    port.BlobRefs
	Nodes   port.NodeRepository
	Blobs   port.BlobStore
	Shares  port.ShareRepository
	Secrets port.Secrets
	Clock   port.Clock
	// MaxUploadBytes caps a single upload; 0 means no cap.
	MaxUploadBytes int64
	// QuotaBytes caps everything the account stores, the trash included
	// (it still takes up space); 0 means no cap.
	QuotaBytes int64
}

// Entry is a node as shown to a caller.
type Entry struct {
	Node domain.Node
	// Shares is the number of live share links pointing at this very node.
	// Only filled in for the admin.
	Shares int
	// Location is the folder path of the node, filled in for search results.
	Location string
}

// Listing describes one node: where it is and, for folders, what is in it.
type Listing struct {
	Entry
	// Path runs from the highest ancestor the caller may see down to the node.
	Path     []domain.Node
	Children []Entry
}

// readableChain loads a node with its ancestors and applies the read rule.
// Callers that may not read get ErrNotFound, so existence is not revealed.
func (l *Library) readableChain(ctx context.Context, p domain.Principal, id domain.NodeID) ([]domain.Node, error) {
	chain, err := l.Nodes.Chain(ctx, id)
	if err != nil {
		return nil, err
	}
	if !domain.CanRead(p, chain) {
		return nil, domain.ErrNotFound
	}
	return chain, nil
}

// RequireWrite is the error a caller gets for trying to change something it
// may not, or nil. Adapters use it to refuse early with the same answer.
func RequireWrite(p domain.Principal) error { return requireWrite(p) }

// RequireMayWrite refuses a caller that may change nothing anywhere, before
// any path is looked at. Where exactly it may write is decided per place.
func RequireMayWrite(p domain.Principal) error {
	if domain.MayWrite(p) {
		return nil
	}
	return requireWrite(p)
}

// writeIn refuses a change at chain to a caller that may not make it there.
// A place the caller cannot even read answers "not found".
func writeIn(p domain.Principal, chain []domain.Node, alter bool) error {
	if err := RequireMayWrite(p); err != nil {
		return err
	}
	ok := domain.CanWriteIn(p, chain)
	if alter {
		ok = domain.CanAlter(p, chain)
	}
	switch {
	case ok:
		return nil
	case !domain.CanRead(p, chain):
		return domain.ErrNotFound
	}
	return fmt.Errorf("%w: this token works inside its own space only", domain.ErrForbidden)
}

func requireWrite(p domain.Principal) error {
	if domain.CanWrite(p) {
		return nil
	}
	if p.Kind == domain.PrincipalAnonymous {
		return domain.ErrUnauthenticated
	}
	return domain.ErrForbidden
}

// liveFolder returns the chain of a folder that can receive content.
func (l *Library) liveFolder(ctx context.Context, id domain.NodeID) ([]domain.Node, error) {
	chain, err := l.Nodes.Chain(ctx, id)
	if err != nil {
		return nil, err
	}
	if !chain[0].IsFolder() {
		return nil, fmt.Errorf("%w: target is not a folder", domain.ErrInvalid)
	}
	if domain.InTrash(chain) {
		return nil, fmt.Errorf("%w: target folder is in the trash", domain.ErrInvalid)
	}
	if domain.Sealed(chain) {
		return nil, fmt.Errorf("%w: this is sealed and can no longer be changed, only deleted whole", domain.ErrSealed)
	}
	return chain, nil
}

func withChild(child domain.Node, parentChain []domain.Node) []domain.Node {
	chain := make([]domain.Node, 0, len(parentChain)+1)
	return append(append(chain, child), parentChain...)
}

// shareCounts maps node ids to their number of live share links.
func (l *Library) shareCounts(ctx context.Context, p domain.Principal) map[domain.NodeID]int {
	counts := map[domain.NodeID]int{}
	if !p.IsAdmin() || l.Shares == nil {
		return counts
	}
	shares, err := l.Shares.List(ctx)
	if err != nil {
		return counts
	}
	now := l.Clock.Now()
	for _, sh := range shares {
		if !sh.Expired(now) {
			counts[sh.NodeID]++
		}
	}
	return counts
}

// Describe returns a node and, if it is a folder, the children the caller
// may read.
func (l *Library) Describe(ctx context.Context, p domain.Principal, id domain.NodeID) (Listing, error) {
	chain, err := l.readableChain(ctx, p, id)
	if err != nil {
		return Listing{}, err
	}
	shared := l.shareCounts(ctx, p)
	out := Listing{Entry: Entry{Node: chain[0], Shares: shared[chain[0].ID]}}
	// Breadcrumb: climb while the caller may read the ancestor too, so a
	// share guest never sees what lies above the shared folder.
	for i := range chain {
		if !domain.CanRead(p, chain[i:]) {
			break
		}
		out.Path = append([]domain.Node{chain[i]}, out.Path...)
	}
	if !chain[0].IsFolder() {
		return out, nil
	}
	children, err := l.Nodes.Children(ctx, id)
	if err != nil {
		return Listing{}, err
	}
	out.Children = []Entry{}
	for _, c := range children {
		if domain.CanRead(p, withChild(c, chain)) {
			out.Children = append(out.Children, Entry{Node: c, Shares: shared[c.ID]})
		}
	}
	return out, nil
}

// Resolve finds the node at a path of names below start, e.g. the file
// "img/logo.png" inside a shared folder. An empty path is start itself.
func (l *Library) Resolve(ctx context.Context, p domain.Principal, start domain.NodeID, names []string) (domain.NodeID, error) {
	// A token confined to a space names paths from the top like anyone else,
	// though it cannot read the top: only where the walk ends decides.
	if p.Scope == "" {
		if _, err := l.readableChain(ctx, p, start); err != nil {
			return "", err
		}
	}
	at := start
	for _, raw := range names {
		name, err := domain.ParseName(raw)
		if err != nil {
			return "", domain.ErrNotFound
		}
		child, err := l.Nodes.FindChild(ctx, at, name)
		if err != nil {
			return "", err
		}
		at = child.ID
	}
	// The end of the walk is what the caller must be allowed to read.
	if _, err := l.readableChain(ctx, p, at); err != nil {
		return "", err
	}
	return at, nil
}

// spaceOf finds the service space a node lies in, given the node's chain.
func (l *Library) spaceOf(ctx context.Context, chain []domain.Node) (domain.Connection, bool) {
	if l.Connections == nil {
		return domain.Connection{}, false
	}
	spaces, err := l.Connections.List(ctx)
	if err != nil {
		return domain.Connection{}, false
	}
	for _, n := range chain {
		for _, s := range spaces {
			if s.Root == n.ID {
				return s, true
			}
		}
	}
	return domain.Connection{}, false
}

// spaceUsed is the size of everything in a space, the trash included.
func (l *Library) spaceUsed(ctx context.Context, s domain.Connection) (int64, error) {
	nodes, err := l.Nodes.Subtree(ctx, s.Root)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, n := range nodes {
		total += n.Size
	}
	return total, nil
}

// sealInSpace seals a node that was just frozen if it lies in a service
// space: there the folder and its artifact must stay the same thing.
func (l *Library) sealInSpace(ctx context.Context, id domain.NodeID) error {
	chain, err := l.Nodes.Chain(ctx, id)
	if err != nil {
		return err
	}
	if _, ok := l.spaceOf(ctx, chain); !ok || domain.Sealed(chain) {
		return nil
	}
	now := l.Clock.Now()
	n := chain[0]
	n.SealedAt = &now
	return l.Nodes.Update(ctx, n)
}

// dropBlob deletes content the library no longer points at, unless a artifact
// still holds it. When in doubt the blob stays.
func (l *Library) dropBlob(ctx context.Context, key string) {
	if l.Refs != nil {
		if used, err := l.Refs.InUse(ctx, key); err != nil || used {
			return
		}
	}
	_ = l.Blobs.Delete(ctx, key)
}

// Seal finishes a file or a folder: from now on nothing in it can be added,
// replaced, renamed, moved or removed. It cannot be undone; the owner can
// still delete the sealed thing as a whole.
func (l *Library) Seal(ctx context.Context, p domain.Principal, id domain.NodeID) (domain.Node, error) {
	if err := RequireMayWrite(p); err != nil {
		return domain.Node{}, err
	}
	chain, err := l.Nodes.Chain(ctx, id)
	if err != nil {
		return domain.Node{}, err
	}
	if err := writeIn(p, chain, true); err != nil {
		return domain.Node{}, err
	}
	n := chain[0]
	switch {
	case n.IsRoot():
		return domain.Node{}, fmt.Errorf("%w: the root folder cannot be sealed", domain.ErrInvalid)
	case domain.InTrash(chain):
		return domain.Node{}, domain.ErrNotFound
	case domain.Sealed(chain):
		return n, nil // already final
	}
	now := l.Clock.Now()
	n.SealedAt = &now
	return n, l.Nodes.Update(ctx, n)
}

// EnsureFolders walks names below start, creating whatever is missing, and
// returns the last folder: mkdir -p.
func (l *Library) EnsureFolders(ctx context.Context, p domain.Principal, start domain.NodeID, names []string) (domain.NodeID, error) {
	if err := RequireMayWrite(p); err != nil {
		return "", err
	}
	at := start
	for _, raw := range names {
		name, err := domain.ParseName(raw)
		if err != nil {
			return "", err
		}
		child, err := l.Nodes.FindChild(ctx, at, name)
		switch {
		case err == nil && child.IsFolder():
			at = child.ID
			continue
		case err == nil:
			return "", fmt.Errorf("%w: %q is a file, not a folder", domain.ErrConflict, name)
		case !errors.Is(err, domain.ErrNotFound):
			return "", err
		}
		made, err := l.CreateFolder(ctx, p, at, raw)
		if errors.Is(err, domain.ErrConflict) {
			// Someone made it between the look and the create.
			if child, ferr := l.Nodes.FindChild(ctx, at, name); ferr == nil && child.IsFolder() {
				at = child.ID
				continue
			}
		}
		if err != nil {
			return "", err
		}
		at = made.ID
	}
	return at, nil
}

func (l *Library) CreateFolder(ctx context.Context, p domain.Principal, parent domain.NodeID, rawName string) (domain.Node, error) {
	if err := RequireMayWrite(p); err != nil {
		return domain.Node{}, err
	}
	name, err := domain.ParseName(rawName)
	if err != nil {
		return domain.Node{}, err
	}
	parentChain, err := l.liveFolder(ctx, parent)
	if err != nil {
		return domain.Node{}, err
	}
	if err := writeIn(p, parentChain, false); err != nil {
		return domain.Node{}, err
	}
	now := l.Clock.Now()
	n := domain.Node{
		ID:        domain.NodeID(l.Secrets.NewID()),
		ParentID:  parent,
		Name:      name,
		Kind:      domain.KindFolder,
		CreatedAt: now,
		UpdatedAt: now,
	}
	return n, l.Nodes.Insert(ctx, n)
}

// OnConflict says what an upload does when the name is already taken.
type OnConflict string

const (
	ConflictError   OnConflict = "error"
	ConflictRename  OnConflict = "rename"
	ConflictReplace OnConflict = "replace"
)

type UploadInput struct {
	Parent     domain.NodeID
	Name       string
	Content    io.Reader
	OnConflict OnConflict
	// ExpectSHA, when set, makes a replace conditional: it only happens if
	// the current content still has this hash ("" = the file must not exist
	// yet). Editors use it to avoid overwriting someone else's change.
	ExpectSHA *string
}

// Upload stores a file. The bytes go to the blob store first and the node is
// recorded after; if recording fails the blob is removed again, so the tree
// never points at missing content.
func (l *Library) Upload(ctx context.Context, p domain.Principal, in UploadInput) (domain.Node, error) {
	if err := RequireMayWrite(p); err != nil {
		return domain.Node{}, err
	}
	name, err := domain.ParseName(in.Name)
	if err != nil {
		return domain.Node{}, err
	}
	parentChain, err := l.liveFolder(ctx, in.Parent)
	if err != nil {
		return domain.Node{}, err
	}
	if err := writeIn(p, parentChain, false); err != nil {
		return domain.Node{}, err
	}

	existing, err := l.Nodes.FindChild(ctx, in.Parent, name)
	exists := err == nil
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.Node{}, err
	}
	if in.ExpectSHA != nil {
		current := ""
		if exists {
			current = existing.SHA256
		}
		if exists && !existing.IsFolder() && current != *in.ExpectSHA || !exists && *in.ExpectSHA != "" {
			return domain.Node{}, fmt.Errorf("%w: the file was changed by someone else", domain.ErrConflict)
		}
	}
	replace := false
	if exists {
		switch in.OnConflict {
		case ConflictRename:
			if name, err = l.freeName(ctx, in.Parent, name); err != nil {
				return domain.Node{}, err
			}
		case ConflictReplace:
			if existing.IsFolder() {
				return domain.Node{}, fmt.Errorf("%w: a folder with this name already exists", domain.ErrConflict)
			}
			if existing.SealedAt != nil {
				return domain.Node{}, fmt.Errorf("%w: this is sealed and can no longer be changed, only deleted whole", domain.ErrSealed)
			}
			replace = true
		default:
			return domain.Node{}, fmt.Errorf("%w: a file with this name already exists", domain.ErrConflict)
		}
	}

	// Enforce the size cap while reading; never trust a declared length.
	// The same goes for the quota: stop one byte past whichever limit is
	// nearer, so a too-big upload fails early instead of filling the disk.
	room := int64(-1) // no quota
	if l.QuotaBytes > 0 {
		_, used, err := l.Nodes.Usage(ctx)
		if err != nil {
			return domain.Node{}, err
		}
		if replace {
			used -= existing.Size // the old content goes away
		}
		room = max(l.QuotaBytes-used, 0)
	}
	limitName := "storage"
	if space, ok := l.spaceOf(ctx, parentChain); ok && space.QuotaBytes > 0 {
		used, err := l.spaceUsed(ctx, space)
		if err != nil {
			return domain.Node{}, err
		}
		if replace {
			used -= existing.Size
		}
		if left := max(space.QuotaBytes-used, 0); room < 0 || left < room {
			room, limitName = left, space.Name
		}
	}
	limit := l.MaxUploadBytes
	if room >= 0 && (limit == 0 || room < limit) {
		limit = room
	}
	content := in.Content
	if l.MaxUploadBytes > 0 || room >= 0 {
		content = io.LimitReader(content, limit+1)
	}
	key := l.Secrets.NewID()
	hash := sha256.New()
	size, err := l.Blobs.Put(ctx, key, io.TeeReader(content, hash))
	// Cleanup must still run if the caller has gone away.
	cleanupCtx := context.WithoutCancel(ctx)
	if err != nil {
		return domain.Node{}, err
	}
	if room >= 0 && size > room {
		_ = l.Blobs.Delete(cleanupCtx, key)
		return domain.Node{}, fmt.Errorf("%w: %s left in %s; emptying the trash frees space",
			domain.ErrQuotaExceeded, humanSize(room), limitName)
	}
	if l.MaxUploadBytes > 0 && size > l.MaxUploadBytes {
		_ = l.Blobs.Delete(cleanupCtx, key)
		return domain.Node{}, fmt.Errorf("%w: the limit is %d bytes", domain.ErrTooLarge, l.MaxUploadBytes)
	}

	now := l.Clock.Now()
	contentType := mime.TypeByExtension(strings.ToLower(path.Ext(name.String())))
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	if replace {
		oldKey := existing.BlobKey
		existing.Size = size
		existing.ContentType = contentType
		existing.BlobKey = key
		existing.SHA256 = hex.EncodeToString(hash.Sum(nil))
		existing.UpdatedAt = now
		if err := l.Nodes.Update(ctx, existing); err != nil {
			_ = l.Blobs.Delete(cleanupCtx, key)
			return domain.Node{}, err
		}
		l.dropBlob(cleanupCtx, oldKey)
		return existing, nil
	}

	n := domain.Node{
		ID:          domain.NodeID(l.Secrets.NewID()),
		ParentID:    in.Parent,
		Name:        name,
		Kind:        domain.KindFile,
		Size:        size,
		ContentType: contentType,
		BlobKey:     key,
		SHA256:      hex.EncodeToString(hash.Sum(nil)),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := l.Nodes.Insert(ctx, n); err != nil {
		_ = l.Blobs.Delete(cleanupCtx, key)
		return domain.Node{}, err
	}
	return n, nil
}

func (l *Library) freeName(ctx context.Context, parent domain.NodeID, name domain.Name) (domain.Name, error) {
	for i := 1; i < 1000; i++ {
		candidate := name.WithSuffix(i)
		_, err := l.Nodes.FindChild(ctx, parent, candidate)
		if errors.Is(err, domain.ErrNotFound) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("%w: could not find a free name", domain.ErrConflict)
}

// OpenFunc reads part of a file's content. length < 0 reads to the end.
type OpenFunc func(ctx context.Context, offset, length int64) (io.ReadCloser, error)

// Open returns a file and a way to read its content.
func (l *Library) Open(ctx context.Context, p domain.Principal, id domain.NodeID) (domain.Node, OpenFunc, error) {
	chain, err := l.readableChain(ctx, p, id)
	if err != nil {
		return domain.Node{}, nil, err
	}
	n := chain[0]
	if n.IsFolder() {
		return domain.Node{}, nil, fmt.Errorf("%w: this is a folder", domain.ErrInvalid)
	}
	return n, l.opener(n), nil
}

func (l *Library) opener(n domain.Node) OpenFunc {
	return func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
		return l.Blobs.Get(ctx, n.BlobKey, offset, length)
	}
}

// Patch changes a node's name or place. Nil fields are left alone.
type Patch struct {
	Name   *string
	Parent *domain.NodeID
}

func (l *Library) Update(ctx context.Context, p domain.Principal, id domain.NodeID, patch Patch) (domain.Node, error) {
	if err := RequireMayWrite(p); err != nil {
		return domain.Node{}, err
	}
	n, err := l.Nodes.Get(ctx, id)
	if err != nil {
		return domain.Node{}, err
	}
	if chain, err := l.Nodes.Chain(ctx, id); err != nil {
		return domain.Node{}, err
	} else if err := writeIn(p, chain, true); err != nil {
		return domain.Node{}, err
	} else if domain.Sealed(chain) {
		return domain.Node{}, fmt.Errorf("%w: this is sealed and can no longer be changed, only deleted whole", domain.ErrSealed)
	}
	if n.IsRoot() && (patch.Name != nil || patch.Parent != nil) {
		return domain.Node{}, fmt.Errorf("%w: the root folder cannot be renamed or moved", domain.ErrInvalid)
	}
	if patch.Name != nil {
		if n.Name, err = domain.ParseName(*patch.Name); err != nil {
			return domain.Node{}, err
		}
	}
	if patch.Parent != nil && *patch.Parent != n.ParentID {
		target, err := l.liveFolder(ctx, *patch.Parent)
		if err != nil {
			return domain.Node{}, err
		}
		if err := writeIn(p, target, false); err != nil {
			return domain.Node{}, err
		}
		for _, anc := range target {
			if anc.ID == n.ID {
				return domain.Node{}, fmt.Errorf("%w: a folder cannot be moved into itself", domain.ErrInvalid)
			}
		}
		n.ParentID = *patch.Parent
	}
	return n, l.Nodes.Update(ctx, n)
}

// Trash hides nodes without deleting anything. They can be restored until
// they are purged.
func (l *Library) Trash(ctx context.Context, p domain.Principal, ids []domain.NodeID) error {
	if err := RequireMayWrite(p); err != nil {
		return err
	}
	now := l.Clock.Now()
	for _, id := range ids {
		n, err := l.Nodes.Get(ctx, id)
		if err != nil {
			return err
		}
		if n.IsRoot() {
			return fmt.Errorf("%w: the root folder cannot be deleted", domain.ErrInvalid)
		}
		if n.TrashedAt != nil {
			continue
		}
		// Something sealed goes whole or not at all, and only at its owner's
		// own hand: a program holding a token cannot unpublish results.
		chain, err := l.Nodes.Chain(ctx, id)
		if err != nil {
			return err
		}
		if err := writeIn(p, chain, true); err != nil {
			return err
		}
		// What is frozen goes whole or not at all: nothing inside it can be
		// removed on its own.
		if domain.Sealed(chain[1:]) {
			return fmt.Errorf("%w: this is sealed and can no longer be changed, only deleted whole", domain.ErrSealed)
		}
		n.TrashedAt = &now
		if err := l.Nodes.Update(ctx, n); err != nil {
			return err
		}
	}
	return nil
}

func (l *Library) ListTrash(ctx context.Context, p domain.Principal) ([]domain.Node, error) {
	if err := requireWrite(p); err != nil {
		return nil, err
	}
	return l.Nodes.Trashed(ctx)
}

// Restore puts a trashed node back. If its folder is gone it lands in the
// root; if its name was taken meanwhile it gets a numbered name.
func (l *Library) Restore(ctx context.Context, p domain.Principal, id domain.NodeID) (domain.Node, error) {
	if err := requireWrite(p); err != nil {
		return domain.Node{}, err
	}
	n, err := l.Nodes.Get(ctx, id)
	if err != nil {
		return domain.Node{}, err
	}
	if n.TrashedAt == nil {
		return n, nil
	}
	parentChain, err := l.Nodes.Chain(ctx, n.ParentID)
	if err != nil || domain.InTrash(parentChain) || domain.Sealed(parentChain) {
		n.ParentID = domain.RootID
	}
	n.TrashedAt = nil
	original := n.Name
	for i := 0; i < 1000; i++ {
		if i > 0 {
			n.Name = original.WithSuffix(i)
		}
		err := l.Nodes.Update(ctx, n)
		if err == nil {
			return n, nil
		}
		if !errors.Is(err, domain.ErrConflict) {
			return domain.Node{}, err
		}
	}
	return domain.Node{}, fmt.Errorf("%w: could not find a free name", domain.ErrConflict)
}

// Purge deletes a trashed node for good.
func (l *Library) Purge(ctx context.Context, p domain.Principal, id domain.NodeID) error {
	if err := requireWrite(p); err != nil {
		return err
	}
	n, err := l.Nodes.Get(ctx, id)
	if err != nil {
		return err
	}
	if n.TrashedAt == nil {
		return fmt.Errorf("%w: only trashed items can be deleted permanently", domain.ErrInvalid)
	}
	return l.purge(ctx, n.ID)
}

func (l *Library) EmptyTrash(ctx context.Context, p domain.Principal) error {
	if err := requireWrite(p); err != nil {
		return err
	}
	_, err := l.purgeTrashedBefore(ctx, l.Clock.Now().Add(time.Hour))
	return err
}

// PurgeExpired is the housekeeping job: it permanently deletes what has been
// in the trash longer than keep. It returns how many items were removed.
func (l *Library) PurgeExpired(ctx context.Context, keep time.Duration) (int, error) {
	return l.purgeTrashedBefore(ctx, l.Clock.Now().Add(-keep))
}

func (l *Library) purgeTrashedBefore(ctx context.Context, cutoff time.Time) (int, error) {
	trashed, err := l.Nodes.Trashed(ctx)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, n := range trashed {
		if n.TrashedAt.Before(cutoff) {
			if err := l.purge(ctx, n.ID); err != nil {
				return count, err
			}
			count++
		}
	}
	return count, nil
}

// purge removes the records first and the bytes second. If it stops halfway
// the worst outcome is an unreferenced blob, never a file without content.
func (l *Library) purge(ctx context.Context, id domain.NodeID) error {
	subtree, err := l.Nodes.Subtree(ctx, id)
	if err != nil {
		return err
	}
	if err := l.Nodes.Delete(ctx, id); err != nil {
		return err
	}
	for _, n := range subtree {
		if n.BlobKey != "" {
			l.dropBlob(ctx, n.BlobKey)
		}
	}
	return nil
}

// ArchiveEntry is one item of a multi-file download. Folder paths end in "/".
type ArchiveEntry struct {
	Path string
	Node domain.Node
	Open OpenFunc
}

const maxArchiveEntries = 100_000

// Archive lists everything under the given nodes that the caller may read.
// How the entries are packaged (zip, tar, ...) is up to the adapter.
func (l *Library) Archive(ctx context.Context, p domain.Principal, ids []domain.NodeID) ([]ArchiveEntry, error) {
	var out []ArchiveEntry
	seen := map[string]bool{}
	for _, id := range ids {
		chain, err := l.readableChain(ctx, p, id)
		if err != nil {
			return nil, err
		}
		name := chain[0].Name.String()
		if chain[0].IsRoot() {
			name = "files"
		}
		// Two selected items may share a name when picked from search results.
		for i := 1; seen[name]; i++ {
			name = domain.Name(chain[0].Name).WithSuffix(i).String()
		}
		seen[name] = true
		if err := l.collect(ctx, p, chain, name, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (l *Library) collect(ctx context.Context, p domain.Principal, chain []domain.Node, at string, out *[]ArchiveEntry) error {
	if len(*out) >= maxArchiveEntries {
		return fmt.Errorf("%w: too many files for one archive", domain.ErrTooLarge)
	}
	n := chain[0]
	if !n.IsFolder() {
		*out = append(*out, ArchiveEntry{Path: at, Node: n, Open: l.opener(n)})
		return nil
	}
	*out = append(*out, ArchiveEntry{Path: at + "/", Node: n})
	children, err := l.Nodes.Children(ctx, n.ID)
	if err != nil {
		return err
	}
	for _, c := range children {
		cc := withChild(c, chain)
		if !domain.CanRead(p, cc) {
			continue
		}
		if err := l.collect(ctx, p, cc, at+"/"+c.Name.String(), out); err != nil {
			return err
		}
	}
	return nil
}

// Search finds readable nodes by name.
func (l *Library) Search(ctx context.Context, p domain.Principal, query string) ([]Entry, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []Entry{}, nil
	}
	found, err := l.Nodes.Search(ctx, query, 200)
	if err != nil {
		return nil, err
	}
	shared := l.shareCounts(ctx, p)
	out := []Entry{}
	for _, n := range found {
		chain, err := l.Nodes.Chain(ctx, n.ID)
		if err != nil || !domain.CanRead(p, chain) || domain.InTrash(chain) {
			continue
		}
		var parts []string
		for i := len(chain) - 2; i >= 1; i-- {
			parts = append(parts, chain[i].Name.String())
		}
		out = append(out, Entry{Node: n, Shares: shared[n.ID], Location: "/" + strings.Join(parts, "/")})
	}
	return out, nil
}

type Usage struct {
	Files int64
	Bytes int64
	Quota int64 // 0 = unlimited
}

func (l *Library) Usage(ctx context.Context, p domain.Principal) (Usage, error) {
	if err := requireWrite(p); err != nil {
		return Usage{}, err
	}
	files, bytes, err := l.Nodes.Usage(ctx)
	return Usage{Files: files, Bytes: bytes, Quota: l.QuotaBytes}, err
}

// humanSize formats a byte count for a message shown to a person.
func humanSize(n int64) string {
	const units = "KMGT"
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v, i := float64(n)/1024, 0
	for v >= 1024 && i < len(units)-1 {
		v, i = v/1024, i+1
	}
	return fmt.Sprintf("%.1f %cB", v, units[i])
}
