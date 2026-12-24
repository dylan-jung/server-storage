package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
)

var ctx = context.Background()

func open(t *testing.T) *DB {
	t.Helper()
	db, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func node(id, parent, name string, kind domain.Kind) domain.Node {
	now := time.UnixMilli(1_800_000_000_000)
	return domain.Node{
		ID: domain.NodeID(id), ParentID: domain.NodeID(parent), Name: domain.Name(name),
		Kind: kind, CreatedAt: now, UpdatedAt: now,
	}
}

func TestNodes(t *testing.T) {
	nodes := open(t).Nodes()

	root, err := nodes.Get(ctx, domain.RootID)
	if err != nil || !root.IsFolder() || root.ParentID != "" {
		t.Fatalf("the root must exist after migration: %+v, %v", root, err)
	}

	for _, n := range []domain.Node{
		node("d1", "root", "docs", domain.KindFolder),
		node("d2", "d1", "2026", domain.KindFolder),
		node("f1", "d2", "보고서.pdf", domain.KindFile),
		node("f2", "root", "100%_done.txt", domain.KindFile),
	} {
		if err := nodes.Insert(ctx, n); err != nil {
			t.Fatalf("insert %s: %v", n.ID, err)
		}
	}

	if err := nodes.Insert(ctx, node("dup", "root", "docs", domain.KindFile)); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := nodes.Get(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing node: %v", err)
	}

	chain, err := nodes.Chain(ctx, "f1")
	if err != nil || len(chain) != 4 || chain[0].ID != "f1" || chain[1].ID != "d2" || chain[3].ID != "root" {
		t.Errorf("chain: %+v, %v", chain, err)
	}
	if chain[0].Name != "보고서.pdf" {
		t.Errorf("names must round-trip: %q", chain[0].Name)
	}
	if _, err := nodes.Chain(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("chain of a missing node: %v", err)
	}

	children, _ := nodes.Children(ctx, "root")
	if len(children) != 2 || children[0].ID != "d1" {
		t.Errorf("folders first: %+v", children)
	}
	if n, err := nodes.FindChild(ctx, "d1", "2026"); err != nil || n.ID != "d2" {
		t.Errorf("FindChild: %+v, %v", n, err)
	}

	// LIKE wildcards in a query are literal characters.
	if found, _ := nodes.Search(ctx, "100%", 10); len(found) != 1 || found[0].ID != "f2" {
		t.Errorf("search for a literal %%: %+v", found)
	}
	if found, _ := nodes.Search(ctx, "%", 10); len(found) != 1 {
		t.Errorf("a bare %% must not match everything: %d", len(found))
	}

	// Trashing frees the name; the trashed row keeps existing.
	d1, _ := nodes.Get(ctx, "d1")
	now := time.UnixMilli(1_800_000_100_000)
	d1.TrashedAt = &now
	if err := nodes.Update(ctx, d1); err != nil {
		t.Fatal(err)
	}
	if err := nodes.Insert(ctx, node("d3", "root", "docs", domain.KindFolder)); err != nil {
		t.Errorf("the name of a trashed node must be reusable: %v", err)
	}
	d1.TrashedAt = nil
	if err := nodes.Update(ctx, d1); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("restoring onto a taken name: %v", err)
	}
	trashed, _ := nodes.Trashed(ctx)
	if len(trashed) != 1 || trashed[0].ID != "d1" || !trashed[0].TrashedAt.Equal(now) {
		t.Errorf("trashed: %+v", trashed)
	}

	sub, _ := nodes.Subtree(ctx, "d1")
	if len(sub) != 3 {
		t.Errorf("subtree: %d nodes", len(sub))
	}
	if err := nodes.Delete(ctx, "d1"); err != nil {
		t.Fatal(err)
	}
	if _, err := nodes.Get(ctx, "f1"); !errors.Is(err, domain.ErrNotFound) {
		t.Error("deleting a folder must delete what is in it")
	}
	if err := nodes.Delete(ctx, domain.RootID); err == nil {
		t.Error("the root must not be deletable")
	}
	if err := nodes.Update(ctx, node("ghost", "root", "x", domain.KindFile)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("updating a missing node: %v", err)
	}
	if files, _, _ := nodes.Usage(ctx); files != 1 {
		t.Errorf("usage: %d files", files)
	}
}

func TestSharesFollowTheirNode(t *testing.T) {
	db := open(t)
	_ = db.Nodes().Insert(ctx, node("f", "root", "f", domain.KindFile))
	exp := time.UnixMilli(1_900_000_000_000)
	share := domain.Share{Token: "tok", NodeID: "f", PasswordHash: "h", ExpiresAt: &exp, CreatedAt: time.UnixMilli(1)}
	if err := db.Shares().Insert(ctx, share); err != nil {
		t.Fatal(err)
	}
	_ = db.Shares().CountDownload(ctx, "tok")
	got, err := db.Shares().Get(ctx, "tok")
	if err != nil || got.Downloads != 1 || !got.ExpiresAt.Equal(exp) || !got.Protected() {
		t.Errorf("share round-trip: %+v, %v", got, err)
	}
	_ = db.Nodes().Delete(ctx, "f")
	if _, err := db.Shares().Get(ctx, "tok"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a share must go when its node is deleted: %v", err)
	}
}

func TestSessionsAndUsers(t *testing.T) {
	db := open(t)
	if n, _ := db.Users().Count(ctx); n != 0 {
		t.Fatal("fresh database has users")
	}
	u := domain.User{ID: "u", Username: "admin", PasswordHash: "h", CreatedAt: time.UnixMilli(5)}
	if err := db.Users().Insert(ctx, u); err != nil {
		t.Fatal(err)
	}
	if err := db.Users().Insert(ctx, domain.User{ID: "u2", Username: "admin"}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("duplicate username: %v", err)
	}
	if got, err := db.Users().ByUsername(ctx, "admin"); err != nil || got != u {
		t.Errorf("user round-trip: %+v, %v", got, err)
	}

	now := time.UnixMilli(1_000_000)
	_ = db.Sessions().Insert(ctx, domain.Session{TokenHash: "old", Kind: domain.SessionAdmin, Subject: "u", ExpiresAt: now.Add(-time.Second)})
	_ = db.Sessions().Insert(ctx, domain.Session{TokenHash: "live", Kind: domain.SessionShare, Subject: "tok", ExpiresAt: now.Add(time.Hour)})
	_ = db.Sessions().DeleteExpired(ctx, now)
	if _, err := db.Sessions().Get(ctx, "old"); !errors.Is(err, domain.ErrNotFound) {
		t.Error("expired sessions must be removed")
	}
	if s, err := db.Sessions().Get(ctx, "live"); err != nil || s.Kind != domain.SessionShare || s.Subject != "tok" {
		t.Errorf("session round-trip: %+v, %v", s, err)
	}
}

// Data written by one start must open unchanged on the next.
func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Nodes().Insert(ctx, node("f", "root", "keep.txt", domain.KindFile))
	db.Close()

	db, err = Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer db.Close()
	if _, err := db.Nodes().Get(ctx, "f"); err != nil {
		t.Errorf("data lost across restart: %v", err)
	}
	if kids, _ := db.Nodes().Children(ctx, "root"); len(kids) != 1 {
		t.Errorf("migration ran twice? root has %d children", len(kids))
	}
}

// A database written by the first release (schema v1, with the visibility
// column) must open on the current code with its data intact.
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "storage.db")
	old, err := openAt(ctx, path, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.sql.ExecContext(ctx, `
		INSERT INTO nodes (id, parent_id, name, kind, size, blob_key, sha256, visibility, created_at, updated_at)
		VALUES ('d', 'root', 'docs', 'folder', 0, '', '', 'public', 1, 1),
		       ('f', 'd', 'a.txt', 'file', 3, 'key1', 'abc', 'inherit', 2, 3);
		INSERT INTO shares (token, node_id, created_at) VALUES ('tok', 'f', 4);
		UPDATE nodes SET visibility = 'public' WHERE id = 'root';`)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()

	db, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("migrating a v1 database: %v", err)
	}
	defer db.Close()
	f, err := db.Nodes().Get(ctx, "f")
	if err != nil || f.Name != "a.txt" || f.Size != 3 || f.BlobKey != "key1" || f.ParentID != "d" {
		t.Errorf("file after migration: %+v, %v", f, err)
	}
	if chain, err := db.Nodes().Chain(ctx, "f"); err != nil || len(chain) != 3 {
		t.Errorf("chain after migration: %d, %v", len(chain), err)
	}
	if s, err := db.Shares().Get(ctx, "tok"); err != nil || s.NodeID != "f" {
		t.Errorf("share after migration: %+v, %v", s, err)
	}
	if err := db.Nodes().Insert(ctx, node("g", "d", "a.txt", domain.KindFile)); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("the unique-name index must survive the migration: %v", err)
	}
}
