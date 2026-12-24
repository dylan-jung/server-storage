package usecase

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
)

var (
	ctx   = context.Background()
	admin = domain.Principal{Kind: domain.PrincipalAdmin, UserID: "u1"}
	anon  = domain.Anonymous()
)

func (w *world) put(t *testing.T, parent domain.NodeID, name, content string) domain.Node {
	t.Helper()
	n, err := w.lib.Upload(ctx, admin, UploadInput{Parent: parent, Name: name, Content: strings.NewReader(content)})
	if err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return n
}

func (w *world) mkdir(t *testing.T, parent domain.NodeID, name string) domain.Node {
	t.Helper()
	n, err := w.lib.CreateFolder(ctx, admin, parent, name)
	if err != nil {
		t.Fatalf("mkdir %s: %v", name, err)
	}
	return n
}

func (w *world) read(t *testing.T, p domain.Principal, id domain.NodeID) string {
	t.Helper()
	_, open, err := w.lib.Open(ctx, p, id)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	rc, err := open(ctx, 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	return string(b)
}

// guestOf returns the principal of someone holding a fresh link to the node.
func (w *world) guestOf(t *testing.T, id domain.NodeID) domain.Principal {
	t.Helper()
	info, err := w.shares.Create(ctx, admin, NewShare{Node: id})
	if err != nil {
		t.Fatal(err)
	}
	p, _, err := w.shares.Enter(ctx, info.Share.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSetupAndLogin(t *testing.T) {
	w := newWorld()
	if needed, _ := w.auth.SetupRequired(ctx); !needed {
		t.Fatal("a fresh install should need setup")
	}
	if err := w.auth.Setup(ctx, "admin", "short"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("short password: %v", err)
	}
	if err := w.auth.Setup(ctx, "admin", "correct horse"); err != nil {
		t.Fatal(err)
	}
	if err := w.auth.Setup(ctx, "evil", "another password"); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("second setup must be refused: %v", err)
	}

	if _, _, err := w.auth.Login(ctx, "1.2.3.4", "admin", "wrong"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("wrong password: %v", err)
	}
	token, _, err := w.auth.Login(ctx, "1.2.3.4", "admin", "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !w.auth.Authenticate(ctx, token).IsAdmin() {
		t.Error("a valid session should be admin")
	}
	if w.auth.Authenticate(ctx, "made-up").IsAdmin() || w.auth.Authenticate(ctx, "").IsAdmin() {
		t.Error("unknown tokens must be anonymous")
	}

	w.clock.advance(31 * 24 * time.Hour)
	if w.auth.Authenticate(ctx, token).IsAdmin() {
		t.Error("an expired session must be anonymous")
	}

	token, _, _ = w.auth.Login(ctx, "1.2.3.4", "admin", "correct horse")
	_ = w.auth.Logout(ctx, token)
	if w.auth.Authenticate(ctx, token).IsAdmin() {
		t.Error("logout must end the session")
	}
}

func TestLoginRateLimit(t *testing.T) {
	w := newWorld()
	_ = w.auth.Setup(ctx, "admin", "correct horse")
	for i := 0; i < 10; i++ {
		_, _, _ = w.auth.Login(ctx, "attacker", "admin", "guess")
	}
	if _, _, err := w.auth.Login(ctx, "attacker", "admin", "correct horse"); !errors.Is(err, domain.ErrRateLimited) {
		t.Errorf("after 10 failures even the right password must wait: %v", err)
	}
	if _, _, err := w.auth.Login(ctx, "someone-else", "admin", "correct horse"); err != nil {
		t.Errorf("other clients must not be affected: %v", err)
	}
	w.clock.advance(11 * time.Minute)
	if _, _, err := w.auth.Login(ctx, "attacker", "admin", "correct horse"); err != nil {
		t.Errorf("the block must lift after the window: %v", err)
	}
}

func TestOnlyAdminWrites(t *testing.T) {
	w := newWorld()
	f := w.put(t, domain.RootID, "a.txt", "x")
	guest := domain.Principal{Kind: domain.PrincipalShareGuest, ShareRoot: domain.RootID}
	name := "b.txt"

	for _, p := range []domain.Principal{anon, guest} {
		want := domain.ErrUnauthenticated
		if p.Kind == domain.PrincipalShareGuest {
			want = domain.ErrForbidden
		}
		checks := map[string]error{}
		_, checks["upload"] = w.lib.Upload(ctx, p, UploadInput{Parent: domain.RootID, Name: "n", Content: strings.NewReader("x")})
		_, checks["mkdir"] = w.lib.CreateFolder(ctx, p, domain.RootID, "d")
		_, checks["update"] = w.lib.Update(ctx, p, f.ID, Patch{Name: &name})
		checks["trash"] = w.lib.Trash(ctx, p, []domain.NodeID{f.ID})
		_, checks["list trash"] = w.lib.ListTrash(ctx, p)
		_, checks["restore"] = w.lib.Restore(ctx, p, f.ID)
		checks["purge"] = w.lib.Purge(ctx, p, f.ID)
		checks["empty trash"] = w.lib.EmptyTrash(ctx, p)
		_, checks["usage"] = w.lib.Usage(ctx, p)
		_, checks["share"] = w.shares.Create(ctx, p, NewShare{Node: f.ID})
		_, checks["list shares"] = w.shares.List(ctx, p)
		checks["revoke"] = w.shares.Revoke(ctx, p, "x")
		for what, err := range checks {
			if !errors.Is(err, want) {
				t.Errorf("%s as %v: err = %v, want %v", what, p.Kind, err, want)
			}
		}
	}
	if len(w.blobs.data) != 1 {
		t.Errorf("refused uploads must not store anything; blobs = %d", len(w.blobs.data))
	}
}

func TestNothingIsPublic(t *testing.T) {
	w := newWorld()
	dir := w.mkdir(t, domain.RootID, "dir")
	f := w.put(t, dir.ID, "f.txt", "hello")

	if _, err := w.lib.Describe(ctx, anon, domain.RootID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("visitors must not see the root: %v", err)
	}
	if _, _, err := w.lib.Open(ctx, anon, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("visitors must not read a file even with its id: %v", err)
	}
	if _, err := w.lib.Archive(ctx, anon, []domain.NodeID{dir.ID}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("visitors must not archive: %v", err)
	}
	if found, _ := w.lib.Search(ctx, anon, "f"); len(found) != 0 {
		t.Errorf("visitors must find nothing: %+v", found)
	}
}

func TestShareCountsAndSearch(t *testing.T) {
	w := newWorld()
	dir := w.mkdir(t, domain.RootID, "dir")
	f := w.put(t, dir.ID, "report.txt", "x")
	w.guestOf(t, f.ID)
	w.guestOf(t, f.ID)
	expired, _ := w.shares.Create(ctx, admin, NewShare{Node: dir.ID, TTL: time.Hour})
	_ = expired
	w.clock.advance(2 * time.Hour)

	l, _ := w.lib.Describe(ctx, admin, dir.ID)
	if l.Shares != 0 {
		t.Errorf("an expired link must not count: %d", l.Shares)
	}
	if len(l.Children) != 1 || l.Children[0].Shares != 2 {
		t.Errorf("share count on the file: %+v", l.Children)
	}
	found, _ := w.lib.Search(ctx, admin, "report")
	if len(found) != 1 || found[0].Location != "/dir" || found[0].Shares != 2 {
		t.Errorf("search: %+v", found)
	}
	// A guest searching finds only what the share covers.
	other := w.put(t, domain.RootID, "report-secret.txt", "y")
	_ = other
	if found, _ := w.lib.Search(ctx, w.guestOf(t, dir.ID), "report"); len(found) != 1 || found[0].Shares != 0 {
		t.Errorf("guest search: %+v", found)
	}
}

func TestResolve(t *testing.T) {
	w := newWorld()
	site := w.mkdir(t, domain.RootID, "site")
	img := w.mkdir(t, site.ID, "img")
	logo := w.put(t, img.ID, "logo.png", "png")
	secret := w.put(t, domain.RootID, "secret.txt", "s")
	guest := w.guestOf(t, site.ID)

	if id, err := w.lib.Resolve(ctx, guest, site.ID, []string{"img", "logo.png"}); err != nil || id != logo.ID {
		t.Errorf("resolve: %v, %v", id, err)
	}
	if id, err := w.lib.Resolve(ctx, guest, site.ID, nil); err != nil || id != site.ID {
		t.Errorf("empty path: %v, %v", id, err)
	}
	for _, path := range [][]string{{"nope"}, {".."}, {"..", "secret.txt"}, {"img", "../../secret.txt"}} {
		if _, err := w.lib.Resolve(ctx, guest, site.ID, path); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("resolve %v: %v", path, err)
		}
	}
	// Starting anywhere the guest may not read is refused outright.
	if _, err := w.lib.Resolve(ctx, guest, domain.RootID, []string{"secret.txt"}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("resolve from outside the share: %v", err)
	}
	_ = secret
}

func TestUploadConflicts(t *testing.T) {
	w := newWorld()
	first := w.put(t, domain.RootID, "a.txt", "one")

	_, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "a.txt", Content: strings.NewReader("two")})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("default is to refuse: %v", err)
	}
	if len(w.blobs.data) != 1 {
		t.Error("a refused upload must not leave a blob")
	}

	renamed, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "a.txt", Content: strings.NewReader("two"), OnConflict: ConflictRename})
	if err != nil || renamed.Name != "a (1).txt" {
		t.Fatalf("rename: %v, %v", renamed.Name, err)
	}

	replaced, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "a.txt", Content: strings.NewReader("three"), OnConflict: ConflictReplace})
	if err != nil || replaced.ID != first.ID {
		t.Fatalf("replace keeps the node: %v, %v", replaced.ID, err)
	}
	if got := w.read(t, admin, first.ID); got != "three" {
		t.Errorf("content after replace: %q", got)
	}
	if len(w.blobs.data) != 2 {
		t.Errorf("the replaced blob must be removed; blobs = %d", len(w.blobs.data))
	}

	// Conditional replace: an editor holding a stale version must not win.
	stale := first.SHA256
	_, err = w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "a.txt", Content: strings.NewReader("mine"), OnConflict: ConflictReplace, ExpectSHA: &stale})
	if !errors.Is(err, domain.ErrConflict) {
		t.Errorf("stale edit: %v", err)
	}
	fresh := replaced.SHA256
	if _, err = w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "a.txt", Content: strings.NewReader("mine"), OnConflict: ConflictReplace, ExpectSHA: &fresh}); err != nil {
		t.Errorf("fresh edit: %v", err)
	}
}

func TestUploadFailuresLeaveNothing(t *testing.T) {
	w := newWorld()
	w.lib.MaxUploadBytes = 4
	_, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "big", Content: strings.NewReader("12345")})
	if !errors.Is(err, domain.ErrTooLarge) {
		t.Errorf("over the limit: %v", err)
	}
	if _, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "ok", Content: strings.NewReader("1234")}); err != nil {
		t.Errorf("exactly at the limit: %v", err)
	}

	w.nodes.failInsert = true
	_, err = w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "x", Content: strings.NewReader("1")})
	if err == nil {
		t.Fatal("expected the database failure")
	}
	if len(w.blobs.data) != 1 {
		t.Errorf("a blob without a record was left behind; blobs = %d", len(w.blobs.data))
	}

	w.nodes.failInsert = false
	w.blobs.failPut = true
	if _, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "y", Content: strings.NewReader("1")}); err == nil {
		t.Fatal("expected the storage failure")
	}
	if l, _ := w.lib.Describe(ctx, admin, domain.RootID); len(l.Children) != 1 {
		t.Errorf("a record without a blob was left behind: %d children", len(l.Children))
	}

	if _, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: "../evil", Content: strings.NewReader("1")}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("path in name: %v", err)
	}
}

func TestMoveAndRename(t *testing.T) {
	w := newWorld()
	a := w.mkdir(t, domain.RootID, "a")
	b := w.mkdir(t, a.ID, "b")
	f := w.put(t, domain.RootID, "f.txt", "x")
	w.put(t, a.ID, "taken.txt", "y")

	if _, err := w.lib.Update(ctx, admin, a.ID, Patch{Parent: &b.ID}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("moving a folder into its own child: %v", err)
	}
	if _, err := w.lib.Update(ctx, admin, a.ID, Patch{Parent: &a.ID}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("moving a folder into itself: %v", err)
	}
	if _, err := w.lib.Update(ctx, admin, a.ID, Patch{Parent: &f.ID}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("moving into a file: %v", err)
	}
	taken := "taken.txt"
	if _, err := w.lib.Update(ctx, admin, f.ID, Patch{Parent: &a.ID, Name: &taken}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("name clash at the destination: %v", err)
	}
	root, name := domain.RootID, "x"
	if _, err := w.lib.Update(ctx, admin, domain.RootID, Patch{Name: &name}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("renaming the root: %v", err)
	}
	_ = root

	moved, err := w.lib.Update(ctx, admin, f.ID, Patch{Parent: &b.ID})
	if err != nil || moved.ParentID != b.ID {
		t.Fatalf("move: %v", err)
	}
	if got := w.read(t, admin, f.ID); got != "x" {
		t.Errorf("content after move: %q", got)
	}
}

func TestTrashRestorePurge(t *testing.T) {
	w := newWorld()
	dir := w.mkdir(t, domain.RootID, "dir")
	f := w.put(t, dir.ID, "f.txt", "data")
	guest := w.guestOf(t, dir.ID)

	if err := w.lib.Trash(ctx, admin, []domain.NodeID{domain.RootID}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("trashing the root: %v", err)
	}
	if err := w.lib.Purge(ctx, admin, f.ID); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("purging something not in the trash: %v", err)
	}

	if err := w.lib.Trash(ctx, admin, []domain.NodeID{dir.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.lib.Open(ctx, guest, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a file in a trashed folder must be gone for guests: %v", err)
	}
	if len(w.blobs.data) != 1 {
		t.Error("trashing must not delete content")
	}
	if l, _ := w.lib.Describe(ctx, admin, domain.RootID); len(l.Children) != 0 {
		t.Error("trashed folders must leave the listing")
	}

	// The name is free again while the original sits in the trash.
	w.mkdir(t, domain.RootID, "dir")
	restored, err := w.lib.Restore(ctx, admin, dir.ID)
	if err != nil || restored.Name != "dir (1)" {
		t.Fatalf("restore with a taken name: %q, %v", restored.Name, err)
	}
	if got := w.read(t, guest, f.ID); got != "data" {
		t.Errorf("after restore: %q", got)
	}

	_ = w.lib.Trash(ctx, admin, []domain.NodeID{dir.ID})
	if n, _ := w.lib.PurgeExpired(ctx, 30*24*time.Hour); n != 0 {
		t.Errorf("purged too early: %d", n)
	}
	w.clock.advance(31 * 24 * time.Hour)
	if n, err := w.lib.PurgeExpired(ctx, 30*24*time.Hour); n != 1 || err != nil {
		t.Errorf("PurgeExpired = %d, %v", n, err)
	}
	if len(w.blobs.data) != 0 {
		t.Errorf("purging must delete content; blobs = %d", len(w.blobs.data))
	}
	if _, err := w.nodes.Get(ctx, f.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Error("purging a folder must remove what was in it")
	}
}

func TestRestoreWhenParentIsGone(t *testing.T) {
	w := newWorld()
	dir := w.mkdir(t, domain.RootID, "dir")
	f := w.put(t, dir.ID, "f.txt", "data")
	_ = w.lib.Trash(ctx, admin, []domain.NodeID{f.ID})
	_ = w.lib.Trash(ctx, admin, []domain.NodeID{dir.ID})

	restored, err := w.lib.Restore(ctx, admin, f.ID)
	if err != nil || restored.ParentID != domain.RootID {
		t.Errorf("should land in the root: parent=%s err=%v", restored.ParentID, err)
	}
}

func TestArchive(t *testing.T) {
	w := newWorld()
	dir := w.mkdir(t, domain.RootID, "album")
	w.put(t, dir.ID, "1.jpg", "a")
	sub := w.mkdir(t, dir.ID, "sub")
	w.put(t, sub.ID, "2.jpg", "b")
	w.mkdir(t, dir.ID, "empty")
	gone := w.put(t, sub.ID, "gone.jpg", "c")
	_ = w.lib.Trash(ctx, admin, []domain.NodeID{gone.ID})
	outside := w.put(t, domain.RootID, "outside.jpg", "d")

	paths := func(p domain.Principal, ids ...domain.NodeID) string {
		entries, err := w.lib.Archive(ctx, p, ids)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range entries {
			out = append(out, e.Path)
		}
		return strings.Join(out, " ")
	}
	const want = "album/ album/1.jpg album/empty/ album/sub/ album/sub/2.jpg"
	if got := paths(admin, dir.ID); got != want {
		t.Errorf("admin archive: %s", got)
	}
	guest := w.guestOf(t, dir.ID)
	if got := paths(guest, dir.ID); got != want {
		t.Errorf("guest archive: %s", got)
	}
	if got := paths(w.guestOf(t, sub.ID), sub.ID); got != "sub/ sub/2.jpg" {
		t.Errorf("archive of a shared subfolder: %s", got)
	}
	if _, err := w.lib.Archive(ctx, guest, []domain.NodeID{dir.ID, outside.ID}); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("archiving something outside the share: %v", err)
	}
}

func TestShares(t *testing.T) {
	w := newWorld()
	dir := w.mkdir(t, domain.RootID, "shared")
	inside := w.put(t, dir.ID, "in.txt", "inside")
	outside := w.put(t, domain.RootID, "out.txt", "outside")

	open, err := w.shares.Create(ctx, admin, NewShare{Node: dir.ID, TTL: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	guest, _, err := w.shares.Enter(ctx, open.Share.Token, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := w.read(t, guest, inside.ID); got != "inside" {
		t.Errorf("guest read: %q", got)
	}
	if _, _, err := w.lib.Open(ctx, guest, outside.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("a guest must not reach outside the share: %v", err)
	}
	if l, _ := w.lib.Describe(ctx, guest, inside.ID); len(l.Path) != 2 || l.Path[0].ID != dir.ID {
		t.Errorf("a guest's breadcrumb must start at the shared folder: %+v", l.Path)
	}
	if _, _, err := w.shares.Enter(ctx, "no-such-token", ""); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown token: %v", err)
	}

	w.clock.advance(25 * time.Hour)
	if _, _, err := w.shares.Enter(ctx, open.Share.Token, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("expired share: %v", err)
	}

	// Password-protected share.
	locked, _ := w.shares.Create(ctx, admin, NewShare{Node: dir.ID, Password: "sesame"})
	tok := locked.Share.Token
	if _, _, err := w.shares.Enter(ctx, tok, ""); !errors.Is(err, domain.ErrPasswordRequired) {
		t.Errorf("locked share without a grant: %v", err)
	}
	if _, _, err := w.shares.Unlock(ctx, "ip", tok, "wrong"); !errors.Is(err, domain.ErrPasswordRequired) {
		t.Errorf("wrong password: %v", err)
	}
	grant, _, err := w.shares.Unlock(ctx, "ip", tok, "sesame")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.shares.Enter(ctx, tok, grant); err != nil {
		t.Errorf("with a grant: %v", err)
	}
	// A grant for one share must not open another.
	other, _ := w.shares.Create(ctx, admin, NewShare{Node: outside.ID, Password: "different"})
	if _, _, err := w.shares.Enter(ctx, other.Share.Token, grant); !errors.Is(err, domain.ErrPasswordRequired) {
		t.Errorf("grant reused on another share: %v", err)
	}
	// Nor may an admin session token pass as a grant, or the reverse.
	_ = w.auth.Setup(ctx, "admin", "correct horse")
	session, _, _ := w.auth.Login(ctx, "ip", "admin", "correct horse")
	if _, _, err := w.shares.Enter(ctx, tok, session); !errors.Is(err, domain.ErrPasswordRequired) {
		t.Errorf("admin session used as a grant: %v", err)
	}
	if w.auth.Authenticate(ctx, grant).IsAdmin() {
		t.Error("a share grant must never authenticate as admin")
	}

	// A readable address instead of a random token.
	slug, err := w.shares.Create(ctx, admin, NewShare{Node: dir.ID, Slug: "docs"})
	if err != nil || slug.Share.Token != "docs" {
		t.Fatalf("slug: %+v, %v", slug.Share, err)
	}
	if _, _, err := w.shares.Enter(ctx, "docs", ""); err != nil {
		t.Errorf("entering by slug: %v", err)
	}
	if _, err := w.shares.Create(ctx, admin, NewShare{Node: dir.ID, Slug: "docs"}); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("a taken slug: %v", err)
	}
	if _, err := w.shares.Create(ctx, admin, NewShare{Node: dir.ID, Slug: "Bad Slug"}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("a malformed slug: %v", err)
	}

	// Trashing what is shared kills the link; revoking does too.
	_ = w.lib.Trash(ctx, admin, []domain.NodeID{dir.ID})
	if _, _, err := w.shares.Enter(ctx, tok, grant); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("share of a trashed folder: %v", err)
	}
	_ = w.shares.Revoke(ctx, admin, other.Share.Token)
	if _, _, err := w.shares.Enter(ctx, other.Share.Token, ""); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoked share: %v", err)
	}
}

func TestProvision(t *testing.T) {
	w := newWorld()
	if did, err := w.auth.Provision(ctx, "admin", "first password"); err != nil || did != "created" {
		t.Fatalf("fresh install: %q, %v", did, err)
	}
	token, _, err := w.auth.Login(ctx, "c", "admin", "first password")
	if err != nil {
		t.Fatal(err)
	}
	if did, err := w.auth.Provision(ctx, "admin", "first password"); err != nil || did != "" {
		t.Errorf("unchanged settings must do nothing: %q, %v", did, err)
	}
	if !w.auth.Authenticate(ctx, token).IsAdmin() {
		t.Error("an unchanged password must keep sessions")
	}
	if did, err := w.auth.Provision(ctx, "someone-else", "whatever password"); err != nil || did != "" {
		t.Errorf("another name must not touch the account: %q, %v", did, err)
	}
	if _, err := w.auth.Provision(ctx, "admin", "short"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("a too-short new password: %v", err)
	}
	if did, err := w.auth.Provision(ctx, "admin", "second password"); err != nil || did != "updated" {
		t.Fatalf("changed password: %q, %v", did, err)
	}
	if w.auth.Authenticate(ctx, token).IsAdmin() {
		t.Error("changing the password must end existing sessions")
	}
	if _, _, err := w.auth.Login(ctx, "c", "admin", "first password"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("old password after change: %v", err)
	}
	if _, _, err := w.auth.Login(ctx, "c", "admin", "second password"); err != nil {
		t.Errorf("new password: %v", err)
	}
}

func TestQuota(t *testing.T) {
	w := newWorld()
	w.lib.QuotaBytes = 10
	upload := func(name, content string, c OnConflict) error {
		_, err := w.lib.Upload(ctx, admin, UploadInput{Parent: domain.RootID, Name: name, Content: strings.NewReader(content), OnConflict: c})
		return err
	}
	if err := upload("a.txt", "123456", ConflictError); err != nil {
		t.Fatal(err)
	}
	if err := upload("b.txt", "12345", ConflictError); !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Fatalf("6 + 5 bytes into a 10 byte quota: %v", err)
	}
	if len(w.blobs.data) != 1 {
		t.Errorf("a rejected upload must leave no blob behind: %d", len(w.blobs.data))
	}
	if err := upload("b.txt", "1234", ConflictError); err != nil {
		t.Errorf("filling the quota exactly: %v", err)
	}
	// Replacing counts the old content as freed.
	if err := upload("a.txt", "654321", ConflictReplace); err != nil {
		t.Errorf("replacing with the same size when full: %v", err)
	}
	if err := upload("a.txt", "7654321", ConflictReplace); !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Errorf("replacing with something bigger when full: %v", err)
	}
	if got := w.read(t, admin, w.find(t, domain.RootID, "a.txt")); got != "654321" {
		t.Errorf("a rejected replace must keep the old content: %q", got)
	}
	// The trash still takes up space until it is emptied.
	_ = w.lib.Trash(ctx, admin, []domain.NodeID{w.find(t, domain.RootID, "b.txt")})
	if err := upload("c.txt", "1", ConflictError); !errors.Is(err, domain.ErrQuotaExceeded) {
		t.Errorf("trashed files must count: %v", err)
	}
	if err := w.lib.EmptyTrash(ctx, admin); err != nil {
		t.Fatal(err)
	}
	if err := upload("c.txt", "1234", ConflictError); err != nil {
		t.Errorf("after emptying the trash: %v", err)
	}
	if u, _ := w.lib.Usage(ctx, admin); u.Bytes != 10 || u.Quota != 10 {
		t.Errorf("usage: %+v", u)
	}
}

func (w *world) find(t *testing.T, parent domain.NodeID, name string) domain.NodeID {
	t.Helper()
	n, err := w.nodes.FindChild(ctx, parent, domain.Name(name))
	if err != nil {
		t.Fatalf("find %s: %v", name, err)
	}
	return n.ID
}

func TestSeal(t *testing.T) {
	w := newWorld()
	run := w.mkdir(t, domain.RootID, "run-1")
	sub := w.mkdir(t, run.ID, "figs")
	fig := w.put(t, sub.ID, "loss.png", "png")
	other := w.mkdir(t, domain.RootID, "other")
	loose := w.put(t, domain.RootID, "loose.txt", "x")
	token := domain.Principal{Kind: domain.PrincipalAdmin, ViaToken: true}
	guest := w.guestOf(t, run.ID)

	if _, err := w.lib.Seal(ctx, anon, run.ID); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("visitors cannot seal: %v", err)
	}
	if _, err := w.lib.Seal(ctx, admin, domain.RootID); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("sealing the root: %v", err)
	}
	sealed, err := w.lib.Seal(ctx, token, run.ID)
	if err != nil || sealed.SealedAt == nil {
		t.Fatalf("seal: %+v, %v", sealed, err)
	}
	first := *sealed.SealedAt
	w.clock.advance(time.Hour)
	if again, _ := w.lib.Seal(ctx, admin, run.ID); !again.SealedAt.Equal(first) {
		t.Error("sealing twice must keep the first time")
	}

	upload := func(parent domain.NodeID, name string, c OnConflict) error {
		_, err := w.lib.Upload(ctx, admin, UploadInput{Parent: parent, Name: name, Content: strings.NewReader("new"), OnConflict: c})
		return err
	}
	newName := "renamed"
	changes := map[string]error{
		"add a file":            upload(run.ID, "new.txt", ConflictError),
		"add a file deeper":     upload(sub.ID, "new.txt", ConflictError),
		"replace a file":        upload(sub.ID, "loss.png", ConflictReplace),
		"add beside by rename":  upload(sub.ID, "loss.png", ConflictRename),
		"rename a file inside":  second(w.lib.Update(ctx, admin, fig.ID, Patch{Name: &newName})),
		"rename the sealed one": second(w.lib.Update(ctx, admin, run.ID, Patch{Name: &newName})),
		"move a file out":       second(w.lib.Update(ctx, admin, fig.ID, Patch{Parent: &other.ID})),
		"move a file in":        second(w.lib.Update(ctx, admin, loose.ID, Patch{Parent: &sub.ID})),
		"trash a file inside":   w.lib.Trash(ctx, admin, []domain.NodeID{fig.ID}),
		"trash by a token":      w.lib.Trash(ctx, token, []domain.NodeID{run.ID}),
	}
	if _, err := w.lib.CreateFolder(ctx, admin, sub.ID, "more"); !errors.Is(err, domain.ErrSealed) {
		t.Errorf("add a folder: %v", err)
	}
	if _, err := w.lib.EnsureFolders(ctx, admin, run.ID, []string{"figs", "deeper"}); !errors.Is(err, domain.ErrSealed) {
		t.Errorf("mkdir -p inside: %v", err)
	}
	for what, err := range changes {
		if !errors.Is(err, domain.ErrSealed) {
			t.Errorf("%s must be refused as sealed: %v", what, err)
		}
	}
	if got := w.read(t, guest, fig.ID); got != "png" {
		t.Errorf("sealed content must still read the same: %q", got)
	}

	// The owner, logged in, can still delete it whole; the link then dies
	// rather than pointing at anything else.
	if err := w.lib.Trash(ctx, admin, []domain.NodeID{run.ID}); err != nil {
		t.Fatalf("the owner deleting the sealed folder: %v", err)
	}
	if _, _, err := w.lib.Open(ctx, guest, fig.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("after deletion: %v", err)
	}
	// A single sealed file.
	if _, err := w.lib.Seal(ctx, admin, loose.ID); err != nil {
		t.Fatal(err)
	}
	if err := upload(domain.RootID, "loose.txt", ConflictReplace); !errors.Is(err, domain.ErrSealed) {
		t.Errorf("replacing a sealed file: %v", err)
	}
	if err := upload(domain.RootID, "beside.txt", ConflictError); err != nil {
		t.Errorf("a sealed file must not seal its folder: %v", err)
	}
}

func second[T any](_ T, err error) error { return err }
