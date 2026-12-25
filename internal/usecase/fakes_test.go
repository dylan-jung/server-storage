package usecase

// In-memory stand-ins for every port. Use case tests run against these only,
// so a use case that reaches for a real database or disk cannot be tested —
// which is the point.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time          { return c.now }
func (c *fakeClock) advance(d time.Duration) { c.now = c.now.Add(d) }

type fakeSecrets struct{ n int }

func (s *fakeSecrets) NewID() string             { s.n++; return fmt.Sprintf("id%029d", s.n) }
func (s *fakeSecrets) NewToken() string          { s.n++; return fmt.Sprintf("token-%d", s.n) }
func (s *fakeSecrets) HashToken(t string) string { return "h(" + t + ")" }

type fakeHasher struct{}

func (fakeHasher) Hash(pw string) (string, error) { return "hashed:" + pw, nil }
func (fakeHasher) Verify(pw, hash string) bool    { return hash == "hashed:"+pw }

type fakeBlobs struct {
	data    map[string][]byte
	failPut bool
}

func (b *fakeBlobs) Put(ctx context.Context, key string, r io.Reader) (int64, error) {
	if b.failPut {
		return 0, fmt.Errorf("disk full")
	}
	buf, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	b.data[key] = buf
	return int64(len(buf)), nil
}

func (b *fakeBlobs) Get(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	buf, ok := b.data[key]
	if !ok {
		return nil, domain.ErrNotFound
	}
	buf = buf[offset:]
	if length >= 0 && length < int64(len(buf)) {
		buf = buf[:length]
	}
	return io.NopCloser(bytes.NewReader(buf)), nil
}

func (b *fakeBlobs) Delete(ctx context.Context, key string) error { delete(b.data, key); return nil }

func (b *fakeBlobs) Stat(ctx context.Context, key string) (int64, error) {
	buf, ok := b.data[key]
	if !ok {
		return 0, domain.ErrNotFound
	}
	return int64(len(buf)), nil
}

func (b *fakeBlobs) List(ctx context.Context, fn func(string, int64) error) error {
	for k, v := range b.data {
		if err := fn(k, int64(len(v))); err != nil {
			return err
		}
	}
	return nil
}

type fakeNodes struct {
	byID       map[domain.NodeID]domain.Node
	failInsert bool
}

func newFakeNodes() *fakeNodes {
	return &fakeNodes{byID: map[domain.NodeID]domain.Node{
		domain.RootID: {ID: domain.RootID, Kind: domain.KindFolder},
	}}
}

func (f *fakeNodes) Get(ctx context.Context, id domain.NodeID) (domain.Node, error) {
	n, ok := f.byID[id]
	if !ok {
		return domain.Node{}, domain.ErrNotFound
	}
	return n, nil
}

func (f *fakeNodes) Chain(ctx context.Context, id domain.NodeID) ([]domain.Node, error) {
	var chain []domain.Node
	for id != "" {
		n, ok := f.byID[id]
		if !ok {
			return nil, domain.ErrNotFound
		}
		chain = append(chain, n)
		id = n.ParentID
	}
	if len(chain) == 0 {
		return nil, domain.ErrNotFound
	}
	return chain, nil
}

func (f *fakeNodes) sorted(keep func(domain.Node) bool) []domain.Node {
	out := []domain.Node{}
	for _, n := range f.byID {
		if keep(n) {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (f *fakeNodes) Children(ctx context.Context, parent domain.NodeID) ([]domain.Node, error) {
	return f.sorted(func(n domain.Node) bool { return n.ParentID == parent && n.TrashedAt == nil }), nil
}

func (f *fakeNodes) FindChild(ctx context.Context, parent domain.NodeID, name domain.Name) (domain.Node, error) {
	for _, n := range f.byID {
		if n.ParentID == parent && n.Name == name && n.TrashedAt == nil {
			return n, nil
		}
	}
	return domain.Node{}, domain.ErrNotFound
}

func (f *fakeNodes) clash(n domain.Node) bool {
	if n.TrashedAt != nil {
		return false
	}
	for _, o := range f.byID {
		if o.ID != n.ID && o.ParentID == n.ParentID && o.Name == n.Name && o.TrashedAt == nil {
			return true
		}
	}
	return false
}

func (f *fakeNodes) Insert(ctx context.Context, n domain.Node) error {
	if f.failInsert {
		return fmt.Errorf("database is down")
	}
	if f.clash(n) {
		return domain.ErrConflict
	}
	f.byID[n.ID] = n
	return nil
}

func (f *fakeNodes) Update(ctx context.Context, n domain.Node) error {
	if _, ok := f.byID[n.ID]; !ok {
		return domain.ErrNotFound
	}
	if f.clash(n) {
		return domain.ErrConflict
	}
	f.byID[n.ID] = n
	return nil
}

func (f *fakeNodes) Subtree(ctx context.Context, id domain.NodeID) ([]domain.Node, error) {
	out := []domain.Node{}
	var walk func(domain.NodeID)
	walk = func(id domain.NodeID) {
		n, ok := f.byID[id]
		if !ok {
			return
		}
		out = append(out, n)
		for _, c := range f.byID {
			if c.ParentID == id {
				walk(c.ID)
			}
		}
	}
	walk(id)
	return out, nil
}

func (f *fakeNodes) Delete(ctx context.Context, id domain.NodeID) error {
	sub, _ := f.Subtree(ctx, id)
	if len(sub) == 0 {
		return domain.ErrNotFound
	}
	for _, n := range sub {
		delete(f.byID, n.ID)
	}
	return nil
}

func (f *fakeNodes) Trashed(ctx context.Context) ([]domain.Node, error) {
	return f.sorted(func(n domain.Node) bool { return n.TrashedAt != nil }), nil
}

func (f *fakeNodes) Search(ctx context.Context, q string, limit int) ([]domain.Node, error) {
	return f.sorted(func(n domain.Node) bool {
		return n.TrashedAt == nil && !n.IsRoot() && strings.Contains(n.Name.String(), q)
	}), nil
}

func (f *fakeNodes) Usage(ctx context.Context) (int64, int64, error) {
	var files, bytes int64
	for _, n := range f.byID {
		if n.Kind == domain.KindFile {
			files++
			bytes += n.Size
		}
	}
	return files, bytes, nil
}

type fakeUsers struct{ users []domain.User }

func (f *fakeUsers) Count(ctx context.Context) (int, error) { return len(f.users), nil }
func (f *fakeUsers) Insert(ctx context.Context, u domain.User) error {
	f.users = append(f.users, u)
	return nil
}
func (f *fakeUsers) ByUsername(ctx context.Context, name string) (domain.User, error) {
	for _, u := range f.users {
		if u.Username == name {
			return u, nil
		}
	}
	return domain.User{}, domain.ErrNotFound
}

func (f *fakeUsers) Owner(ctx context.Context) (domain.User, error) {
	if len(f.users) == 0 {
		return domain.User{}, domain.ErrNotFound
	}
	return f.users[0], nil
}
func (f *fakeUsers) SetSubject(ctx context.Context, id, subject string) error {
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].Subject = subject
		}
	}
	return nil
}
func (f *fakeUsers) SetPassword(ctx context.Context, id, hash string) error {
	for i := range f.users {
		if f.users[i].ID == id {
			f.users[i].PasswordHash = hash
		}
	}
	return nil
}

type fakeSessions struct{ byHash map[string]domain.Session }

func (f *fakeSessions) DeleteBySubject(ctx context.Context, subject string) error {
	for h, s := range f.byHash {
		if s.Subject == subject {
			delete(f.byHash, h)
		}
	}
	return nil
}

func (f *fakeSessions) Insert(ctx context.Context, s domain.Session) error {
	f.byHash[s.TokenHash] = s
	return nil
}
func (f *fakeSessions) Get(ctx context.Context, h string) (domain.Session, error) {
	s, ok := f.byHash[h]
	if !ok {
		return domain.Session{}, domain.ErrNotFound
	}
	return s, nil
}
func (f *fakeSessions) Delete(ctx context.Context, h string) error { delete(f.byHash, h); return nil }
func (f *fakeSessions) DeleteExpired(ctx context.Context, now time.Time) error {
	for h, s := range f.byHash {
		if s.Expired(now) {
			delete(f.byHash, h)
		}
	}
	return nil
}

type fakeShares struct{ byToken map[string]domain.Share }

func (f *fakeShares) Insert(ctx context.Context, s domain.Share) error {
	if _, taken := f.byToken[s.Token]; taken {
		return domain.ErrConflict
	}
	f.byToken[s.Token] = s
	return nil
}
func (f *fakeShares) Get(ctx context.Context, t string) (domain.Share, error) {
	s, ok := f.byToken[t]
	if !ok {
		return domain.Share{}, domain.ErrNotFound
	}
	return s, nil
}
func (f *fakeShares) List(ctx context.Context) ([]domain.Share, error) {
	out := []domain.Share{}
	for _, s := range f.byToken {
		out = append(out, s)
	}
	return out, nil
}
func (f *fakeShares) Delete(ctx context.Context, t string) error {
	if _, ok := f.byToken[t]; !ok {
		return domain.ErrNotFound
	}
	delete(f.byToken, t)
	return nil
}
func (f *fakeShares) CountDownload(ctx context.Context, t string) error {
	s := f.byToken[t]
	s.Downloads++
	f.byToken[t] = s
	return nil
}

// world wires every use case to the fakes.
type world struct {
	clock    *fakeClock
	nodes    *fakeNodes
	blobs    *fakeBlobs
	sessions *fakeSessions
	auth     *Auth
	lib      *Library
	shares   *Shares
}

func newWorld() *world {
	w := &world{
		clock:    &fakeClock{now: time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)},
		nodes:    newFakeNodes(),
		blobs:    &fakeBlobs{data: map[string][]byte{}},
		sessions: &fakeSessions{byHash: map[string]domain.Session{}},
	}
	secrets := &fakeSecrets{}
	w.auth = &Auth{Users: &fakeUsers{}, Sessions: w.sessions, Hasher: fakeHasher{}, Secrets: secrets, Clock: w.clock}
	shares := &fakeShares{byToken: map[string]domain.Share{}}
	w.lib = &Library{Nodes: w.nodes, Blobs: w.blobs, Shares: shares, Secrets: secrets, Clock: w.clock}
	w.shares = &Shares{
		Shares: shares, Nodes: w.nodes, Sessions: w.sessions,
		Hasher: fakeHasher{}, Secrets: secrets, Clock: w.clock,
	}
	return w
}
