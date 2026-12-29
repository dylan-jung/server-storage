package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/infra/config"
	"github.com/dylan-jung/cabinet/internal/usecase"
)

// These tests drive the real wiring (SQLite + local disk) over HTTP.

type client struct {
	t    *testing.T
	base string
	http *http.Client
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, http: &http.Client{Jar: jar}}
}

func (c *client) do(method, path string, body io.Reader, headers ...string) (*http.Response, []byte) {
	c.t.Helper()
	req, err := http.NewRequest(method, c.base+path, body)
	if err != nil {
		c.t.Fatal(err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res, b
}

// json sends a JSON body, checks the status and decodes the reply.
func (c *client) json(method, path string, in any, wantStatus int) map[string]any {
	c.t.Helper()
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	res, b := c.do(method, path, body, "Content-Type", "application/json")
	if res.StatusCode != wantStatus {
		c.t.Fatalf("%s %s = %d, want %d: %s", method, path, res.StatusCode, wantStatus, b)
	}
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return out
}

func (c *client) upload(folder, name, content string) string {
	c.t.Helper()
	res, b := c.do("POST", "/api/nodes/"+folder+"/files?name="+url.QueryEscape(name), strings.NewReader(content))
	if res.StatusCode != http.StatusCreated {
		c.t.Fatalf("upload %s = %d: %s", name, res.StatusCode, b)
	}
	var n struct{ ID string }
	_ = json.Unmarshal(b, &n)
	return n.ID
}

// lastApp is the application behind the server start made last. The tests
// below use it to mint tokens that are not confined to a space: the product
// offers none, but they exercise the access levels on their own.
var lastApp *app

// mint makes an unconfined token of the given access and returns its record
// and its "Bearer …" header value.
func mint(t *testing.T, name, access, below string) (domain.APIToken, string) {
	t.Helper()
	owner := domain.Principal{Kind: domain.PrincipalAdmin, UserID: "test"}
	rec, secret, err := lastApp.tokens.Create(context.Background(), owner, usecase.NewToken{
		Name: name, ReadOnly: access != domain.AccessWrite,
		Publish: access == domain.AccessPublish || access == domain.AccessIssue,
		Issue:   access == domain.AccessIssue, IssuePrefix: below,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rec, "Bearer " + secret
}

func start(t *testing.T) (admin, visitor *client, dataDir string) {
	dataDir = t.TempDir()
	a, err := compose(context.Background(), config.Config{
		DataDir: dataDir, DatabasePath: filepath.Join(dataDir, "storage.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	lastApp = a
	api := a.api(slog.New(slog.DiscardHandler))
	srv := httptest.NewServer(api.Handler())
	t.Cleanup(func() { srv.Close(); a.close() })

	admin, visitor = newClient(t, srv.URL), newClient(t, srv.URL)
	if s := visitor.json("GET", "/api/session", nil, 200); s["setupRequired"] != true {
		t.Fatalf("fresh server: %v", s)
	}
	admin.json("POST", "/api/setup", map[string]string{"username": "admin", "password": "correct horse"}, 200)
	if s := admin.json("GET", "/api/session", nil, 200); s["admin"] != true || s["setupRequired"] != false {
		t.Fatalf("after setup: %v", s)
	}
	return admin, visitor, dataDir
}

func TestFilesEndToEnd(t *testing.T) {
	admin, visitor, dataDir := start(t)

	folder := admin.json("POST", "/api/nodes/root/folders", map[string]string{"name": "자료"}, 201)["id"].(string)
	file := admin.upload(folder, "메모.txt", "0123456789")
	page := admin.upload(folder, "page.html", "<script>alert(1)</script>")

	// The bytes are on disk under an opaque key, not under the file's name.
	found := false
	_ = filepath.WalkDir(filepath.Join(dataDir, "blobs"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			found = true
			if strings.Contains(p, "메모") {
				t.Errorf("file name leaked into storage path: %s", p)
			}
		}
		return nil
	})
	if !found {
		t.Error("no blob was written to the data directory")
	}

	// Nothing is reachable without a login or a share link.
	for _, path := range []string{"/api/nodes/" + file + "/content", "/api/nodes/root", "/api/archive?ids=" + folder, "/api/search?q=txt"} {
		res, body := visitor.do("GET", path, nil)
		if res.StatusCode == 200 && !strings.Contains(string(body), `"results":[]`) {
			t.Errorf("visitor GET %s = %d %s", path, res.StatusCode, body)
		}
	}
	if res, _ := visitor.do("POST", "/api/nodes/root/files?name=x", strings.NewReader("x")); res.StatusCode != 401 {
		t.Errorf("visitor upload = %d", res.StatusCode)
	}
	if res, _ := visitor.do("DELETE", "/api/nodes/"+file, nil); res.StatusCode != 401 {
		t.Errorf("visitor delete = %d", res.StatusCode)
	}

	res, body := admin.do("GET", "/api/nodes/"+file+"/content", nil)
	if res.StatusCode != 200 || string(body) != "0123456789" {
		t.Fatalf("admin read = %d %q", res.StatusCode, body)
	}
	if got := res.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("nosniff header: %q", got)
	}
	if got := res.Header.Get("Content-Disposition"); !strings.Contains(got, "%EB%A9%94%EB%AA%A8.txt") {
		t.Errorf("file name in Content-Disposition: %q", got)
	}

	// The folder shared under a readable address; files inside by path.
	admin.json("POST", "/api/shares", map[string]any{"nodeId": folder, "slug": "docs"}, 201)
	admin.json("POST", "/api/shares", map[string]any{"nodeId": folder, "slug": "docs"}, 409)
	if n := admin.json("GET", "/api/nodes/root", nil, 200)["children"].([]any)[0].(map[string]any); n["shares"].(float64) != 1 {
		t.Errorf("the listing must show the folder is shared: %v", n)
	}

	raw := "/s/docs/raw/" + url.PathEscape("메모.txt")
	res, body = visitor.do("GET", raw, nil, "Range", "bytes=2-5")
	if res.StatusCode != 206 || string(body) != "2345" || res.Header.Get("Content-Range") != "bytes 2-5/10" {
		t.Errorf("range = %d %q %q", res.StatusCode, body, res.Header.Get("Content-Range"))
	}
	res, _ = visitor.do("GET", raw, nil, "If-None-Match", res.Header.Get("ETag"))
	if res.StatusCode != 304 {
		t.Errorf("conditional request = %d", res.StatusCode)
	}
	for _, bad := range []string{"/s/docs/raw/nope.txt", "/s/docs/raw/../x", "/s/docs/raw/%2e%2e/x", "/s/nope/raw/x"} {
		if res, _ := visitor.do("GET", bad, nil); res.StatusCode != 404 && res.StatusCode != 400 {
			t.Errorf("GET %s = %d", bad, res.StatusCode)
		}
	}

	res, _ = visitor.do("GET", "/s/docs/raw/page.html", nil)
	if csp := res.Header.Get("Content-Security-Policy"); !strings.HasPrefix(csp, "sandbox") || strings.Contains(csp, "allow-same-origin") {
		t.Errorf("uploaded HTML must be sandboxed away from our origin: %q", csp)
	}
	_ = page

	// Folder download.
	sub := admin.json("POST", "/api/nodes/"+folder+"/folders", map[string]string{"name": "하위"}, 201)["id"].(string)
	admin.upload(sub, "깊은 파일.bin", strings.Repeat("z", 70_000))
	res, body = visitor.do("GET", "/api/s/docs/archive?ids="+folder, nil)
	if res.StatusCode != 200 {
		t.Fatalf("archive = %d: %s", res.StatusCode, body)
	}
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatalf("not a valid zip: %v", err)
	}
	contents := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc) // also verifies each CRC
		rc.Close()
		if err != nil {
			t.Fatalf("%s: %v", f.Name, err)
		}
		contents[f.Name] = string(b)
		if f.NonUTF8 {
			t.Errorf("%s is not flagged as UTF-8", f.Name)
		}
	}
	if contents["자료/메모.txt"] != "0123456789" || len(contents["자료/하위/깊은 파일.bin"]) != 70_000 {
		t.Errorf("zip contents: %v", keys(contents))
	}
	if _, ok := contents["자료/하위/"]; !ok {
		t.Errorf("folders must be in the zip: %v", keys(contents))
	}

	// Rename, then trash and restore.
	admin.json("PATCH", "/api/nodes/"+file, map[string]string{"name": "renamed.txt"}, 200)
	if res, _ := admin.do("DELETE", "/api/nodes/"+file, nil); res.StatusCode != 204 {
		t.Fatalf("trash = %d", res.StatusCode)
	}
	if res, _ := visitor.do("GET", "/s/docs/raw/renamed.txt", nil); res.StatusCode != 404 {
		t.Errorf("trashed file still readable through the share = %d", res.StatusCode)
	}
	if items := admin.json("GET", "/api/trash", nil, 200)["items"].([]any); len(items) != 1 {
		t.Errorf("trash listing: %v", items)
	}
	admin.json("POST", "/api/trash/"+file+"/restore", nil, 200)
	if res, body := visitor.do("GET", "/s/docs/raw/renamed.txt", nil); res.StatusCode != 200 || string(body) != "0123456789" {
		t.Errorf("after restore = %d %q", res.StatusCode, body)
	}

	// Logging out ends write access.
	admin.json("POST", "/api/logout", nil, 200)
	if res, _ := admin.do("POST", "/api/nodes/root/files?name=y", strings.NewReader("y")); res.StatusCode != 401 {
		t.Errorf("upload after logout = %d", res.StatusCode)
	}
}

func keys(m map[string]string) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSharesEndToEnd(t *testing.T) {
	admin, visitor, _ := start(t)
	folder := admin.json("POST", "/api/nodes/root/folders", map[string]string{"name": "shared"}, 201)["id"].(string)
	file := admin.upload(folder, "in.txt", "inside")
	outside := admin.upload("root", "out.txt", "outside")

	share := admin.json("POST", "/api/shares", map[string]any{"nodeId": folder, "password": "sesame"}, 201)
	base := "/api/s/" + share["token"].(string)

	info := visitor.json("GET", base, nil, 200)
	if info["unlocked"] != false || info["node"] != nil {
		t.Errorf("a locked share must reveal nothing: %v", info)
	}
	if res, _ := visitor.do("GET", base+"/nodes/"+file+"/content", nil); res.StatusCode != 401 {
		t.Errorf("locked share content = %d", res.StatusCode)
	}
	visitor.json("POST", base+"/unlock", map[string]string{"password": "wrong"}, 401)
	visitor.json("POST", base+"/unlock", map[string]string{"password": "sesame"}, 200)

	info = visitor.json("GET", base, nil, 200)
	if info["unlocked"] != true || info["node"].(map[string]any)["name"] != "shared" {
		t.Errorf("unlocked share: %v", info)
	}
	if res, body := visitor.do("GET", base+"/nodes/"+file+"/content", nil); res.StatusCode != 200 || string(body) != "inside" {
		t.Errorf("share content = %d %q", res.StatusCode, body)
	}
	if res, _ := visitor.do("GET", base+"/nodes/"+outside+"/content", nil); res.StatusCode != 404 {
		t.Errorf("reaching outside the share = %d", res.StatusCode)
	}
	if res, _ := visitor.do("GET", base+"/archive?ids="+folder, nil); res.StatusCode != 200 {
		t.Errorf("share archive = %d", res.StatusCode)
	}
	// The grant opens the share, not the regular API.
	if res, _ := visitor.do("GET", "/api/nodes/"+file+"/content", nil); res.StatusCode != 404 {
		t.Errorf("share grant used on the main API = %d", res.StatusCode)
	}

	shares := admin.json("GET", "/api/shares", nil, 200)["shares"].([]any)
	if len(shares) != 1 || shares[0].(map[string]any)["downloads"].(float64) != 2 {
		t.Errorf("download count: %v", shares)
	}

	if res, _ := admin.do("DELETE", "/api/shares/"+share["token"].(string), nil); res.StatusCode != 204 {
		t.Fatalf("revoke = %d", res.StatusCode)
	}
	if res, _ := visitor.do("GET", base, nil); res.StatusCode != 404 {
		t.Errorf("revoked share = %d", res.StatusCode)
	}
}

func TestCrossSiteWritesAreRefused(t *testing.T) {
	admin, _, _ := start(t)
	// A logged-in browser being steered by another site.
	res, _ := admin.do("POST", "/api/nodes/root/files?name=x", strings.NewReader("x"),
		"Origin", "https://evil.example", "Sec-Fetch-Site", "cross-site")
	if res.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site upload = %d, want 403", res.StatusCode)
	}
	if kids := admin.json("GET", "/api/nodes/root", nil, 200)["children"].([]any); len(kids) != 0 {
		t.Errorf("the cross-site upload went through: %v", kids)
	}
}

func TestImport(t *testing.T) {
	admin, _, dataDir := start(t)
	src := t.TempDir()
	_ = os.MkdirAll(filepath.Join(src, "sub"), 0o755)
	_ = os.WriteFile(filepath.Join(src, "a.md"), []byte("# hi"), 0o644)
	_ = os.WriteFile(filepath.Join(src, "sub", "b.txt"), []byte("b"), 0o644)
	_ = os.Symlink("/etc/hostname", filepath.Join(src, "link"))

	a, err := compose(context.Background(), config.Config{
		DataDir: dataDir, DatabasePath: filepath.Join(dataDir, "storage.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	if err := importDir(context.Background(), log, a.library, src); err != nil {
		t.Fatal(err)
	}
	// Running it again must not fail on the folders that now exist.
	if err := importDir(context.Background(), log, a.library, src); err != nil {
		t.Fatalf("second import: %v", err)
	}
	a.close()

	names := map[string]bool{}
	for _, c := range admin.json("GET", "/api/nodes/root", nil, 200)["children"].([]any) {
		names[c.(map[string]any)["name"].(string)] = true
	}
	if !names["a.md"] || !names["a (1).md"] || !names["sub"] || names["link"] || len(names) != 3 {
		t.Errorf("imported names: %v", names)
	}
}

// A program's way in: an API token and paths instead of a login and ids.
func TestTokensAndPaths(t *testing.T) {
	admin, bot, _ := start(t)

	made, rw := mint(t, "ci", "write", "")
	_, ro := mint(t, "viewer", "read", "")
	if !strings.HasPrefix(rw, "Bearer cab_") {
		t.Errorf("token format: %v", rw)
	}
	// A master key acts as the owner, settings included: it connects a
	// service and makes that connection's tokens. Only master keys themselves
	// stay with the login.
	master := "Bearer " + admin.json("POST", "/api/tokens", map[string]any{"name": "agent"}, 201)["token"].(string)
	if list := admin.json("GET", "/api/tokens", nil, 200)["tokens"].([]any); len(list) != 3 || list[0].(map[string]any)["token"] != nil {
		t.Errorf("the list must not reveal tokens: %v", list)
	}
	res, body := bot.do("POST", "/api/spaces", strings.NewReader(`{"name":"svc"}`), "Content-Type", "application/json", "Authorization", master)
	if res.StatusCode != 201 {
		t.Fatalf("a master key connecting a service = %d %s", res.StatusCode, body)
	}
	var svc map[string]any
	json.Unmarshal(body, &svc)
	if res, body := bot.do("POST", "/api/spaces/"+svc["id"].(string)+"/tokens", strings.NewReader(`{"name":"t","access":"read"}`), "Content-Type", "application/json", "Authorization", master); res.StatusCode != 201 {
		t.Errorf("a master key making a connection token = %d %s", res.StatusCode, body)
	}
	for _, c := range [][2]string{{"GET", "/api/tokens"}, {"POST", "/api/tokens"}, {"DELETE", "/api/tokens/" + made.ID}} {
		if res, _ := bot.do(c[0], c[1], strings.NewReader(`{"name":"more"}`), "Content-Type", "application/json", "Authorization", master); res.StatusCode != 403 {
			t.Errorf("a master key managing master keys, %s = %d", c[0], res.StatusCode)
		}
	}

	// Upload by path creates the folders on the way.
	file := "/api/fs/" + url.PathEscape("보고서") + "/2026/q4.txt"
	if res, body := bot.do("PUT", file, strings.NewReader("v1"), "Authorization", rw); res.StatusCode != 201 {
		t.Fatalf("put = %d %s", res.StatusCode, body)
	}
	if res, _ := bot.do("PUT", file, strings.NewReader("version two"), "Authorization", rw); res.StatusCode != 201 {
		t.Errorf("a second put replaces: %d", res.StatusCode)
	}
	if res, body := bot.do("GET", file, nil, "Authorization", ro); res.StatusCode != 200 || string(body) != "version two" {
		t.Errorf("get = %d %q", res.StatusCode, body)
	}
	if res, body := bot.do("GET", file+"?stat", nil, "Authorization", ro); res.StatusCode != 200 || !strings.Contains(string(body), `"size":11`) {
		t.Errorf("stat = %d %s", res.StatusCode, body)
	}
	if res, _ := bot.do("PUT", file+"?conflict=error", strings.NewReader("x"), "Authorization", rw); res.StatusCode != 409 {
		t.Errorf("conflict=error on an existing file: %d", res.StatusCode)
	}
	if res, _ := bot.do("PUT", file+"/under-a-file.txt", strings.NewReader("x"), "Authorization", rw); res.StatusCode != 409 {
		t.Errorf("a file used as a folder: %d", res.StatusCode)
	}

	// A folder lists as JSON and downloads as a zip.
	dir := "/api/fs/" + url.PathEscape("보고서")
	res, body = bot.do("GET", dir, nil, "Authorization", ro)
	if res.StatusCode != 200 || !strings.Contains(string(body), `"name":"2026"`) {
		t.Errorf("folder listing = %d %s", res.StatusCode, body)
	}
	res, body = bot.do("GET", dir+"?zip", nil, "Authorization", ro)
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if res.StatusCode != 200 || err != nil || len(zr.File) != 3 {
		t.Errorf("zip = %d, %v", res.StatusCode, err)
	}
	if res, _ := bot.do("POST", "/api/fs/a/b/c", nil, "Authorization", rw); res.StatusCode != 200 {
		t.Errorf("mkdir = %d", res.StatusCode)
	}
	if res, _ := bot.do("GET", "/api/fs/a/b/c", nil, "Authorization", ro); res.StatusCode != 200 {
		t.Errorf("made folder = %d", res.StatusCode)
	}

	// Limits of each kind of caller.
	for _, try := range []struct {
		method, path, auth string
		want               int
	}{
		{"PUT", "/api/fs/x.txt", ro, 403},
		{"DELETE", file, ro, 403},
		{"DELETE", "/api/fs/does-not-exist", ro, 403},
		{"POST", "/api/fs/new", ro, 403},
		{"GET", file, "Bearer cab_wrong", 404},
		{"GET", file, "", 404},
		{"PUT", "/api/fs/x.txt", "", 401},
		{"GET", "/api/fs/../etc/passwd", rw, 404},
	} {
		var headers []string
		if try.auth != "" {
			headers = []string{"Authorization", try.auth}
		}
		var in io.Reader
		if try.method == "PUT" || try.method == "POST" {
			in = strings.NewReader(`{"name":"x"}`)
			headers = append(headers, "Content-Type", "application/json")
		}
		if res, body := bot.do(try.method, try.path, in, headers...); res.StatusCode != try.want {
			t.Errorf("%s %s as %.12s = %d, want %d: %s", try.method, try.path, try.auth, res.StatusCode, try.want, body)
		}
	}

	if res, _ := bot.do("DELETE", file, nil, "Authorization", rw); res.StatusCode != 204 {
		t.Errorf("delete = %d", res.StatusCode)
	}
	if res, _ := bot.do("GET", file, nil, "Authorization", rw); res.StatusCode != 404 {
		t.Errorf("after delete = %d", res.StatusCode)
	}

	// Sealing a run: fixed for good, readable from another site through its link.
	bot.do("PUT", "/api/fs/runs/r1/metrics.json", strings.NewReader(`{"acc":0.9}`), "Authorization", rw)
	// Nobody asks for a seal any more (freezing an artifact is the only way
	// in), but what is sealed must still hold.
	if res, _ := bot.do("POST", "/api/fs/runs/r1?seal", nil, "Authorization", rw); res.StatusCode != 200 {
		t.Fatalf("?seal is now just a folder request = %d", res.StatusCode)
	}
	sealID := domain.NodeID(admin.json("GET", "/api/fs/runs/r1?stat", nil, 200)["node"].(map[string]any)["id"].(string))
	if _, err := lastApp.library.Seal(context.Background(), domain.Principal{Kind: domain.PrincipalAdmin, UserID: "test"}, sealID); err != nil {
		t.Fatal(err)
	}
	if res, body := bot.do("PUT", "/api/fs/runs/r1/metrics.json", strings.NewReader("{}"), "Authorization", rw); res.StatusCode != 409 || !strings.Contains(string(body), `"sealed"`) {
		t.Errorf("writing into a sealed run = %d %s", res.StatusCode, body)
	}
	if res, _ := bot.do("DELETE", "/api/fs/runs/r1/metrics.json", nil, "Authorization", rw); res.StatusCode != 409 {
		t.Errorf("deleting a file out of a sealed run = %d", res.StatusCode)
	}
	runID := admin.json("GET", "/api/fs/runs/r1?stat", nil, 200)["node"].(map[string]any)["id"].(string)
	link := admin.json("POST", "/api/shares", map[string]any{"nodeId": runID}, 201)["token"].(string)
	res, body = bot.do("GET", "/s/"+link+"/raw/metrics.json", nil, "Origin", "https://labbook.example")
	if res.StatusCode != 200 || string(body) != `{"acc":0.9}` || res.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("cross-origin read = %d %q, ACAO %q", res.StatusCode, body, res.Header.Get("Access-Control-Allow-Origin"))
	}
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content type of a json file: %q", ct)
	}
	if res, _ := bot.do("GET", "/api/fs/runs/r1/metrics.json", nil, "Origin", "https://labbook.example", "Authorization", ro); res.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Error("the private API must not be readable from other sites")
	}

	// A revoked token stops working at once.
	admin.json("DELETE", "/api/tokens/"+made.ID, nil, 204)
	if res, _ := bot.do("GET", dir, nil, "Authorization", rw); res.StatusCode != 404 {
		t.Errorf("revoked token = %d", res.StatusCode)
	}
}

func TestArtifacts(t *testing.T) {
	admin, bot, _ := start(t)
	// Artifacts are made inside a space, so the folders used here are spaces.
	for _, name := range []string{"vision", "x"} {
		admin.json("POST", "/api/spaces", map[string]any{"name": name}, 201)
	}
	_, rw := mint(t, "agent", "write", "")
	_, ro := mint(t, "viewer", "read", "")
	put := func(path, content string) {
		t.Helper()
		if res, body := bot.do("PUT", "/api/fs/"+path, strings.NewReader(content), "Authorization", rw); res.StatusCode != 201 {
			t.Fatalf("put %s = %d %s", path, res.StatusCode, body)
		}
	}
	freeze := func(auth string, in map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		res, body := bot.do("POST", "/api/bundles", bytes.NewReader(raw), "Authorization", auth, "Content-Type", "application/json")
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		return res.StatusCode, out
	}
	run := "vision/aug-sweep/r1"
	put(run+"/figures/acc.png", "PNG-1")
	put(run+"/table.csv", "a,b\n1,2\n")
	put(run+"/page.html", "<script>alert(1)</script>")
	put(run+"/manifest.json", `{"description":"three strengths","metrics":{"acc":0.63},"mine":{"keep":true},
		"files":[{"path":"figures/acc.png","title":"Accuracy","kind":"figure","note":"kept"}],
		"external":[{"title":"checkpoint","target":"s3://x/y"}], "id":"forged", "schema":"other"}`)

	_, pub := mint(t, "labbook", "publish", "")
	if res, body := bot.do("GET", "/api/me", nil, "Authorization", pub); res.StatusCode != 200 ||
		!strings.Contains(string(body), `"access":"publish"`) || !strings.Contains(string(body), `"name":"labbook"`) || !strings.Contains(string(body), `"canWrite":false`) {
		t.Errorf("me = %d %s", res.StatusCode, body)
	}
	if res, _ := bot.do("GET", "/api/me", nil, "Authorization", "Bearer cab_wrong"); res.StatusCode != 401 {
		t.Errorf("me with a bad token = %d", res.StatusCode)
	}
	if res, _ := bot.do("PUT", "/api/fs/"+run+"/x.txt", strings.NewReader("x"), "Authorization", pub); res.StatusCode != 403 {
		t.Errorf("a publish token writing = %d", res.StatusCode)
	}
	if res, _ := bot.do("DELETE", "/api/fs/"+run+"/table.csv", nil, "Authorization", pub); res.StatusCode != 403 {
		t.Errorf("a publish token deleting = %d", res.StatusCode)
	}
	code0, viaPub := freeze(pub, map[string]any{"path": run + "/table.csv", "title": "only the table"})
	if code0 != 201 {
		t.Fatalf("a publish token freezing = %d %v", code0, viaPub)
	}
	if res, _ := bot.do("DELETE", "/api/bundles/"+viaPub["id"].(string), nil, "Authorization", pub); res.StatusCode != 403 {
		t.Errorf("a publish token deleting a artifact = %d", res.StatusCode)
	}
	if res, _ := bot.do("DELETE", "/api/bundles/"+viaPub["id"].(string), nil, "Authorization", rw); res.StatusCode != 204 {
		t.Errorf("cleanup = %d", res.StatusCode)
	}
	if code, _ := freeze(ro, map[string]any{"path": run}); code != 403 {
		t.Errorf("read-only freeze = %d", code)
	}
	if code, _ := freeze(rw, map[string]any{"path": "vision/nope"}); code != 404 {
		t.Errorf("freezing nothing = %d", code)
	}
	if code, _ := freeze(rw, map[string]any{"path": ""}); code != 400 {
		t.Errorf("freezing the root = %d", code)
	}
	code, made := freeze(rw, map[string]any{"path": run, "title": "Aug sweep"})
	if code != 201 || made["files"].(float64) != 3 || made["bytes"].(float64) != 38 {
		t.Fatalf("freeze = %d %v", code, made)
	}
	id := made["id"].(string)
	if len(id) < 40 || !strings.HasSuffix(made["url"].(string), "/a/"+id) || !strings.HasSuffix(made["manifestUrl"].(string), "/a/"+id+"/manifest.json") {
		t.Errorf("addresses: %v", made)
	}
	if code, again := freeze(rw, map[string]any{"path": run, "title": "Aug sweep"}); code != 200 || again["id"] != id {
		t.Errorf("the same content must give the same artifact: %d %v", code, again["id"])
	}

	// Anyone with the address reads it, from any site, with no login.
	res, body := bot.do("GET", "/a/"+id+"/manifest.json", nil, "Origin", "https://labbook.example")
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil || res.StatusCode != 200 {
		t.Fatalf("manifest = %d %s", res.StatusCode, body)
	}
	if res.Header.Get("Access-Control-Allow-Origin") != "*" || !strings.Contains(res.Header.Get("Cache-Control"), "immutable") {
		t.Errorf("manifest headers: %v", res.Header)
	}
	if m["schema"] != "labbook-artifact/1" || m["id"] != id || m["title"] != "Aug sweep" || m["description"] != "three strengths" ||
		m["project"] != "vision" || m["experiment"] != "aug-sweep" || m["run"] != "r1" {
		t.Errorf("manifest fields: %v", m)
	}
	if m["mine"].(map[string]any)["keep"] != true || len(m["external"].([]any)) != 1 || m["metrics"].(map[string]any)["acc"] != 0.63 {
		t.Errorf("fields the store does not know must be kept: %v", m)
	}
	files := m["files"].([]any)
	first := files[0].(map[string]any)
	if len(files) != 3 || first["path"] != "figures/acc.png" || first["title"] != "Accuracy" || first["note"] != "kept" ||
		first["mediaType"] != "image/png" || first["size"].(float64) != 5 || len(first["sha256"].(string)) != 64 {
		t.Errorf("file entries: %v", files)
	}
	if table := files[2].(map[string]any); table["path"] != "table.csv" || table["kind"] != "table" {
		t.Errorf("a guessed kind: %v", table)
	}

	res, body = bot.do("GET", "/a/"+id+"/raw/figures/acc.png", nil, "Origin", "https://labbook.example")
	if res.StatusCode != 200 || string(body) != "PNG-1" || res.Header.Get("Content-Type") != "image/png" ||
		res.Header.Get("ETag") != `"`+first["sha256"].(string)+`"` || res.Header.Get("Access-Control-Allow-Origin") != "*" ||
		!strings.HasPrefix(res.Header.Get("Content-Disposition"), "inline") {
		t.Errorf("raw = %d %q %v", res.StatusCode, body, res.Header)
	}
	if res, body := bot.do("GET", "/a/"+id+"/raw/table.csv", nil, "Range", "bytes=2-4"); res.StatusCode != 206 || string(body) != "b\n1" {
		t.Errorf("range = %d %q", res.StatusCode, body)
	}
	if res, _ := bot.do("GET", "/a/"+id+"/raw/page.html", nil); res.Header.Get("Content-Security-Policy") != "sandbox allow-scripts allow-downloads" {
		t.Errorf("html runs its scripts, but without our origin: %q", res.Header.Get("Content-Security-Policy"))
	}
	if res, _ := bot.do("OPTIONS", "/a/"+id+"/raw/table.csv", nil, "Origin", "https://labbook.example", "Access-Control-Request-Method", "GET", "Access-Control-Request-Headers", "range"); res.StatusCode != 204 || !strings.Contains(res.Header.Get("Access-Control-Allow-Headers"), "Range") {
		t.Errorf("preflight = %d %v", res.StatusCode, res.Header)
	}
	if res, _ := bot.do("HEAD", "/a/"+id+"/raw/table.csv", nil); res.StatusCode != 200 || res.Header.Get("Content-Length") != "8" {
		t.Errorf("head = %d %v", res.StatusCode, res.Header)
	}
	for _, missing := range []string{"/a/" + id + "/raw/nope.txt", "/a/" + id + "/raw/manifest.json", "/a/unknown/manifest.json"} {
		if res, _ := bot.do("GET", missing, nil); res.StatusCode != 404 {
			t.Errorf("%s = %d", missing, res.StatusCode)
		}
	}

	// The folder it was made from is fixed too; a changed result is a new
	// folder and a new artifact. The folders go away; the artifacts do not.
	if res, _ := bot.do("PUT", "/api/fs/"+run+"/figures/acc.png", strings.NewReader("PNG-2 changed"), "Authorization", rw); res.StatusCode != 409 {
		t.Errorf("overwriting a file of a frozen folder = %d", res.StatusCode)
	}
	put("vision/aug-sweep/r2/figures/acc.png", "PNG-2 changed")
	put("vision/aug-sweep/r2/table.csv", "a,b\n1,2\n")
	code, second := freeze(rw, map[string]any{"path": "vision/aug-sweep/r2", "title": "Aug sweep"})
	if code != 201 || second["id"] == id {
		t.Errorf("changed content is a new artifact: %d %v", code, second["id"])
	}
	bot.do("DELETE", "/api/fs/vision", nil, "Authorization", rw)
	admin.json("DELETE", "/api/trash", nil, 204)
	if res, body := bot.do("GET", "/a/"+id+"/raw/table.csv", nil); res.StatusCode != 200 || string(body) != "a,b\n1,2\n" {
		t.Errorf("after purging the source = %d %q", res.StatusCode, body)
	}
	// Space held only by artifacts still counts: 38 bytes, plus the second run (13 and 8).
	if used := admin.json("GET", "/api/usage", nil, 200)["bytes"].(float64); used != 38+13+8 {
		t.Errorf("usage with only artifacts left = %v", used)
	}
	if list := admin.json("GET", "/api/bundles", nil, 200)["bundles"].([]any); len(list) != 2 {
		t.Errorf("list: %v", list)
	}

	// A manifest that describes a file that is not there is refused.
	put("x/y/z/a.txt", "a")
	put("x/y/z/manifest.json", `{"files":[{"path":"b.txt"}]}`)
	if code, out := freeze(rw, map[string]any{"path": "x/y/z"}); code != 400 || !strings.Contains(out["error"].(string), "b.txt") {
		t.Errorf("a manifest naming a missing file = %d %v", code, out)
	}
	// One file alone makes a artifact too.
	code, single := freeze(rw, map[string]any{"path": "x/y/z/a.txt"})
	if res, body := bot.do("GET", "/a/"+single["id"].(string)+"/raw/a.txt", nil); code != 201 || res.StatusCode != 200 || string(body) != "a" {
		t.Errorf("single file artifact = %d, %d %q", code, res.StatusCode, body)
	}

	// Deleting: the address says gone, not "never existed".
	if res, _ := bot.do("DELETE", "/api/bundles/"+id, nil, "Authorization", ro); res.StatusCode != 403 {
		t.Errorf("read-only delete = %d", res.StatusCode)
	}
	if res, _ := bot.do("DELETE", "/api/bundles/"+id, nil, "Authorization", rw); res.StatusCode != 204 {
		t.Errorf("delete = %d", res.StatusCode)
	}
	for _, gone := range []string{"/a/" + id, "/a/" + id + "/manifest.json", "/a/" + id + "/raw/table.csv"} {
		res, body := bot.do("GET", gone, nil)
		if res.StatusCode != 410 || !strings.Contains(string(body), `"error":"gone"`) || res.Header.Get("Access-Control-Allow-Origin") != "*" {
			t.Errorf("%s after deletion = %d %s", gone, res.StatusCode, body)
		}
	}
	// The second artifact has the same table.csv and must still have it.
	if res, body := bot.do("GET", "/a/"+second["id"].(string)+"/raw/table.csv", nil); res.StatusCode != 200 || string(body) != "a,b\n1,2\n" {
		t.Errorf("a blob shared with a deleted artifact = %d %q", res.StatusCode, body)
	}
	if used := admin.json("GET", "/api/usage", nil, 200)["bytes"].(float64); used != 13+8+1+28 {
		t.Errorf("usage after deleting the first artifact = %v", used)
	}
}

func TestUploadTickets(t *testing.T) {
	admin, bot, _ := start(t)
	admin.json("POST", "/api/spaces", map[string]any{"name": "labbook"}, 201)
	tok := func(in map[string]any) string {
		access, _ := in["access"].(string)
		if access == "" {
			access = "write"
		}
		below, _ := in["uploadsBelow"].(string)
		_, bearer := mint(t, in["name"].(string), access, below)
		return bearer
	}
	issuer := tok(map[string]any{"name": "labbook", "access": "issue", "uploadsBelow": "labbook"})
	pub := tok(map[string]any{"name": "pub", "access": "publish"})
	rw := tok(map[string]any{"name": "rw"})
	issue := func(auth string, in map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		res, body := bot.do("POST", "/api/uploads", bytes.NewReader(raw), "Authorization", auth, "Content-Type", "application/json")
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		return res.StatusCode, out
	}
	if res, body := bot.do("GET", "/api/me", nil, "Authorization", issuer); !strings.Contains(string(body), `"canIssue":true`) ||
		!strings.Contains(string(body), `"uploadsBelow":"labbook"`) || !strings.Contains(string(body), `"canWrite":false`) || !strings.Contains(string(body), `"access":"issue"`) {
		t.Errorf("me = %d %s", res.StatusCode, body)
	}
	bot.do("PUT", "/api/fs/secret/plan.txt", strings.NewReader("private"), "Authorization", rw)
	bot.do("PUT", "/api/fs/labbook/old/run/a.txt", strings.NewReader("old"), "Authorization", rw)

	for what, c := range map[string]struct {
		auth string
		path string
		want int
	}{
		"a publish token":      {pub, "labbook/p/r1", 403},
		"outside the prefix":   {issuer, "secret/x", 403},
		"a look-alike prefix":  {issuer, "labbook2/x", 403},
		"the prefix itself":    {issuer, "labbook", 403},
		"nothing":              {issuer, "", 400},
		"a folder that exists": {issuer, "labbook/old/run", 409},
		"no credential":        {"", "labbook/p/r1", 401},
		"dots":                 {issuer, "labbook/../secret", 400},
	} {
		if code, out := issue(c.auth, map[string]any{"prefix": c.path}); code != c.want {
			t.Errorf("issuing with %s = %d %v, want %d", what, code, out, c.want)
		}
	}
	if code, _ := issue(issuer, map[string]any{"prefix": "labbook/p/long", "ttlSeconds": 7200}); code != 400 {
		t.Errorf("a two-hour ticket = %d", code)
	}
	if res, _ := bot.do("PUT", "/api/fs/labbook/x.txt", strings.NewReader("x"), "Authorization", issuer); res.StatusCode != 403 {
		t.Errorf("an issue token writing directly = %d", res.StatusCode)
	}

	code, made := issue(issuer, map[string]any{"prefix": "labbook/p/r1", "ttlSeconds": 300})
	if code != 201 || !strings.HasPrefix(made["ticket"].(string), "cabu_") || !strings.HasSuffix(made["putUrl"].(string), "/u/"+made["ticket"].(string)+"/") {
		t.Fatalf("issue = %d %v", code, made)
	}
	u := "/u/" + made["ticket"].(string) + "/"
	// The ticket alone uploads, from any origin, with no other credential.
	if res, body := bot.do("PUT", u+"figures/acc.png", strings.NewReader("PNG"), "Origin", "tauri://localhost", "Sec-Fetch-Site", "cross-site"); res.StatusCode != 201 || res.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("ticket put = %d %s", res.StatusCode, body)
	}
	bot.do("PUT", u+"manifest.json", strings.NewReader(`{"description":"from a ticket"}`))
	if res, _ := bot.do("PUT", u+"figures/acc.png", strings.NewReader("again")); res.StatusCode != 409 {
		t.Errorf("a ticket overwriting = %d", res.StatusCode)
	}
	if res, _ := bot.do("PUT", u+"../../secret/plan.txt", strings.NewReader("x")); res.StatusCode < 400 {
		t.Errorf("a ticket escaping its folder = %d", res.StatusCode)
	}
	for _, m := range []string{"GET", "DELETE"} {
		if res, _ := bot.do(m, u+"figures/acc.png", nil); res.StatusCode < 400 || res.StatusCode == 410 {
			t.Errorf("a ticket doing %s = %d", m, res.StatusCode)
		}
	}
	// A ticket is not an API token.
	if res, _ := bot.do("GET", "/api/fs/secret/plan.txt", nil, "Authorization", "Bearer "+made["ticket"].(string)); res.StatusCode != 404 {
		t.Errorf("a ticket used as a token = %d", res.StatusCode)
	}
	if res, _ := bot.do("PUT", "/u/cabu_wrong/a.txt", strings.NewReader("x")); res.StatusCode != 404 {
		t.Errorf("a wrong ticket = %d", res.StatusCode)
	}

	res, body := bot.do("POST", u+"finish", strings.NewReader(`{"title":"Run one"}`), "Content-Type", "application/json")
	var b map[string]any
	_ = json.Unmarshal(body, &b)
	if res.StatusCode != 201 || b["title"] != "Run one" || b["files"].(float64) != 1 || b["path"] != "labbook/p/r1" {
		t.Fatalf("finish = %d %s", res.StatusCode, body)
	}
	if res, got := bot.do("GET", "/a/"+b["id"].(string)+"/raw/figures/acc.png", nil); res.StatusCode != 200 || string(got) != "PNG" {
		t.Errorf("the artifact = %d %q", res.StatusCode, got)
	}
	if _, got := bot.do("GET", "/a/"+b["id"].(string)+"/manifest.json", nil); !strings.Contains(string(got), "from a ticket") {
		t.Errorf("manifest: %s", got)
	}
	// Used up.
	if res, _ := bot.do("PUT", u+"late.txt", strings.NewReader("x")); res.StatusCode != 404 {
		t.Errorf("put after finish = %d", res.StatusCode)
	}
	if res, _ := bot.do("POST", u+"finish", nil); res.StatusCode != 404 {
		t.Errorf("finish twice = %d", res.StatusCode)
	}
	// An empty upload cannot be finished, and stays open.
	_, empty := issue(issuer, map[string]any{"prefix": "labbook/p/r2"})
	if res, _ := bot.do("POST", "/u/"+empty["ticket"].(string)+"/finish", nil); res.StatusCode != 400 {
		t.Errorf("finishing nothing = %d", res.StatusCode)
	}
}

func TestSpaces(t *testing.T) {
	admin, bot, _ := start(t)
	made := admin.json("POST", "/api/spaces", map[string]any{"name": "labbook", "quotaMB": 0.001}, 201)
	root, tokens := made["rootId"].(string), "/api/spaces/"+made["id"].(string)+"/tokens"
	// One service, several tokens, each with rights of its own.
	auth := "Bearer " + admin.json("POST", tokens, map[string]any{"name": "server", "access": "issue"}, 201)["token"].(string)
	reader := "Bearer " + admin.json("POST", tokens, map[string]any{"name": "viewer", "access": "read", "expiresInDays": 7}, 201)["token"].(string)
	writer := "Bearer " + admin.json("POST", tokens, map[string]any{"name": "agent", "access": "write"}, 201)["token"].(string)
	admin.json("POST", tokens, map[string]any{"name": "x", "access": "everything"}, 400)
	if list := admin.json("GET", tokens, nil, 200)["tokens"].([]any); len(list) != 3 || list[0].(map[string]any)["space"] != "labbook" {
		t.Errorf("tokens of the space = %v", list)
	}
	if res, _ := bot.do("GET", "/api/spaces/nope/tokens", nil); res.StatusCode != 401 {
		t.Errorf("tokens of a space without a login = %d", res.StatusCode)
	}
	_, rw := mint(t, "rw", "write", "")
	bot.do("PUT", "/api/fs/private/plan.txt", strings.NewReader("mine"), "Authorization", rw)
	// A token of the space sees the space and nothing else.
	for _, tok := range []string{auth, reader} {
		for path, want := range map[string]int{
			"/api/fs/private/plan.txt": 404, "/api/fs/": 404, "/api/fs/labbook?stat": 200,
			"/api/search?q=plan": 200, "/api/spaces": 403, "/api/usage": 403,
		} {
			res, body := bot.do("GET", path, nil, "Authorization", tok)
			if res.StatusCode != want || strings.Contains(string(body), "plan.txt") {
				t.Errorf("space token GET %s = %d %s, want %d", path, res.StatusCode, body, want)
			}
		}
		if res, _ := bot.do("PUT", "/api/fs/labbook/direct.txt", strings.NewReader("x"), "Authorization", tok); res.StatusCode != 403 {
			t.Errorf("space token writing directly = %d", res.StatusCode)
		}
	}
	admin.json("POST", "/api/spaces", map[string]any{"name": "labbook"}, 409)

	post := func(url string, in map[string]any, headers ...string) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(in)
		res, body := bot.do("POST", url, bytes.NewReader(raw), append(headers, "Content-Type", "application/json")...)
		var out map[string]any
		_ = json.Unmarshal(body, &out)
		return res.StatusCode, out
	}
	// A write token of the space writes inside it, and only inside it.
	steps := []struct {
		what, method, path string
		want               int
	}{
		{"writing inside", "PUT", "/api/fs/labbook/notes/a.txt", 201},
		{"writing outside", "PUT", "/api/fs/private/b.txt", 404},
		{"making a folder at the top", "POST", "/api/fs/elsewhere", 404},
		{"deleting outside", "DELETE", "/api/fs/private/plan.txt", 404},
		{"deleting the space itself", "DELETE", "/api/fs/labbook", 403},
		{"deleting inside", "DELETE", "/api/fs/labbook/notes/a.txt", 204},
		{"the trash", "GET", "/api/trash", 403},
		{"usage of the library", "GET", "/api/usage", 403},
	}
	for _, c := range steps {
		res, body := bot.do(c.method, c.path, strings.NewReader("x"), "Authorization", writer)
		if res.StatusCode != c.want {
			t.Errorf("space write token, %s = %d %s, want %d", c.what, res.StatusCode, body, c.want)
		}
	}
	if res, body := bot.do("GET", "/api/fs/private/plan.txt", nil, "Authorization", rw); res.StatusCode != 200 || string(body) != "mine" {
		t.Errorf("the file outside the space was touched: %d %s", res.StatusCode, body)
	}
	if res, body := bot.do("GET", "/api/me", nil, "Authorization", writer); !strings.Contains(string(body), `"access":"write"`) || !strings.Contains(string(body), `"confined":true`) {
		t.Errorf("me for the space write token = %d %s", res.StatusCode, body)
	}

	// The service's token works inside its space and nowhere else.
	if code, _ := post("/api/uploads", map[string]any{"prefix": "elsewhere/x"}, "Authorization", auth); code != 403 {
		t.Errorf("ticket outside the space = %d", code)
	}
	if code, _ := post("/api/uploads", map[string]any{"prefix": "labbook/vision/r0"}, "Authorization", reader); code != 403 {
		t.Errorf("ticket from the read-only token = %d", code)
	}
	if code, _ := post("/api/bundles", map[string]any{"path": "private"}, "Authorization", auth); code != 404 {
		t.Errorf("freezing outside the space = %d", code)
	}
	code, ticket := post("/api/uploads", map[string]any{"prefix": "labbook/vision/r1"}, "Authorization", auth)
	if code != 201 {
		t.Fatalf("ticket = %d %v", code, ticket)
	}
	put := ticket["putUrl"].(string)
	put = put[strings.Index(put, "/u/"):]
	if res, body := bot.do("PUT", put+"notes.md", strings.NewReader("hello")); res.StatusCode != 201 {
		t.Fatalf("put = %d %s", res.StatusCode, body)
	}
	// The space has a limit of its own, well below the library's.
	if res, body := bot.do("PUT", put+"big.bin", strings.NewReader(strings.Repeat("x", 4096))); res.StatusCode != 507 {
		t.Errorf("over the space limit = %d %s", res.StatusCode, body)
	}
	manifest := `{"description":"A first run.","metrics":{"acc":0.63}}`
	if res, body := bot.do("PUT", put+"manifest.json", strings.NewReader(manifest)); res.StatusCode != 201 {
		t.Fatalf("manifest = %d %s", res.StatusCode, body)
	}
	belongs := []map[string]string{{"kind": "project", "id": "p_1", "name": "Vision"}, {"kind": "note", "id": "n_1", "name": "First try"}}
	code, frozen := post(put+"finish", map[string]any{"title": "Run one", "context": belongs})
	if code != 201 {
		t.Fatalf("finish = %d %v", code, frozen)
	}
	// What it belongs to is kept beside the content, found by id, and can be
	// corrected without touching the content or the address.
	// The artifact remembers the key it came in through: the one that handed
	// out the ticket.
	if by, _ := frozen["storedBy"].(map[string]any); by == nil || by["name"] != "server" || by["id"] == "" {
		t.Errorf("stored by = %v", frozen["storedBy"])
	}
	if c := frozen["context"].([]any); len(c) != 2 || c[1].(map[string]any)["name"] != "First try" {
		t.Errorf("context after freezing = %v", frozen["context"])
	}
	listed := func(query, token string) []any {
		t.Helper()
		res, body := bot.do("GET", "/api/bundles"+query, nil, "Authorization", token)
		var out map[string]any
		json.Unmarshal(body, &out)
		if res.StatusCode != 200 {
			t.Fatalf("list%s = %d %s", query, res.StatusCode, body)
		}
		return out["bundles"].([]any)
	}
	if len(listed("?context=n_1", auth)) != 1 || len(listed("?context=p_1", reader)) != 1 || len(listed("?context=nope", auth)) != 0 {
		t.Error("finding artifacts by what they belong to")
	}
	renamed := `{"context":[{"kind":"project","id":"p_2","name":"Language"},{"kind":"note","id":"n_1","name":"Second try"}]}`
	patch := func(token, body string) int {
		res, _ := bot.do("PATCH", "/api/bundles/"+frozen["id"].(string), strings.NewReader(body), "Content-Type", "application/json", "Authorization", token)
		return res.StatusCode
	}
	if got := patch(reader, renamed); got != 403 {
		t.Errorf("a read token correcting the context = %d", got)
	}
	if got := patch(auth, `{"context":[{"kind":"project","name":"no id"}]}`); got != 400 {
		t.Errorf("a context entry without an id = %d", got)
	}
	if got := patch(auth, renamed); got != 200 {
		t.Errorf("the connection correcting the context = %d", got)
	}
	if len(listed("?context=p_1", auth)) != 0 || len(listed("?context=p_2", auth)) != 1 {
		t.Error("the note moved to another project, but the list did not follow")
	}
	if res, body := bot.do("GET", "/a/"+frozen["id"].(string)+"/manifest.json", nil); res.StatusCode != 200 || strings.Contains(string(body), "Second try") {
		t.Errorf("the frozen manifest must not change: %d %s", res.StatusCode, body)
	}

	spaces := admin.json("GET", "/api/spaces", nil, 200)["spaces"].([]any)
	if s := spaces[0].(map[string]any); len(spaces) != 1 || s["artifacts"].(float64) != 1 || s["usedBytes"].(float64) == 0 {
		t.Errorf("spaces = %v", spaces)
	}
	// Walking down the space, the frozen folder shows up as an artifact.
	child := func(parent, name string) map[string]any {
		t.Helper()
		for _, c := range admin.json("GET", "/api/nodes/"+parent, nil, 200)["children"].([]any) {
			if c := c.(map[string]any); c["name"] == name {
				return c
			}
		}
		t.Fatalf("no %s in %s", name, parent)
		return nil
	}
	run := child(child(root, "vision")["id"].(string), "r1")
	art, _ := run["artifact"].(map[string]any)
	if art == nil || art["title"] != "Run one" || art["description"] != "A first run." || run["sealedAt"] == nil {
		t.Errorf("artifact entry = %v", run)
	}
	inside := admin.json("GET", "/api/nodes/"+run["id"].(string), nil, 200)
	if inside["space"].(map[string]any)["name"] != "labbook" || inside["node"].(map[string]any)["artifact"] == nil {
		t.Errorf("listing inside = %v", inside)
	}
	// Raising the limit lets more in.
	admin.json("PATCH", "/api/spaces/"+made["id"].(string), map[string]any{"quotaMB": 1}, 204)
	_, ticket = post("/api/uploads", map[string]any{"prefix": "labbook/vision/r2"}, "Authorization", auth)
	put = ticket["putUrl"].(string)
	put = put[strings.Index(put, "/u/"):]
	if res, body := bot.do("PUT", put+"big.bin", strings.NewReader(strings.Repeat("x", 4096))); res.StatusCode != 201 {
		t.Errorf("after raising the limit = %d %s", res.StatusCode, body)
	}

	// A connection clears up after itself: its write token deletes an
	// artifact of its space, files and all. Lesser tokens and artifacts
	// elsewhere are out of reach.
	artID := art["id"].(string)
	// The owner's own folders are not a place for artifacts: only a space is.
	admin.json("POST", "/api/bundles", map[string]any{"path": "private", "title": "Mine"}, 400)
	if code, _ := post("/api/uploads", map[string]any{"prefix": "private/run"}, "Authorization", rw); code != 400 {
		t.Errorf("an upload ticket outside every space = %d", code)
	}
	admin.json("POST", "/api/spaces", map[string]any{"name": "elsewhere"}, 201)
	bot.do("PUT", "/api/fs/elsewhere/run/a.txt", strings.NewReader("theirs"), "Authorization", rw)
	other := admin.json("POST", "/api/bundles", map[string]any{"path": "elsewhere/run", "title": "Theirs"}, 201)["id"].(string)
	for _, c := range []struct {
		what, id, auth string
		want           int
	}{
		{"a read token", artID, reader, 403},
		{"an issue token", artID, auth, 403},
		{"a write token, an artifact outside its space", other, writer, 404},
		{"a write token, its own artifact", artID, writer, 204},
		{"a write token, again", artID, writer, 204},
	} {
		if res, body := bot.do("DELETE", "/api/bundles/"+c.id+"?files", nil, "Authorization", c.auth); res.StatusCode != c.want {
			t.Errorf("%s deleting = %d %s, want %d", c.what, res.StatusCode, body, c.want)
		}
	}
	if res, _ := bot.do("GET", "/a/"+artID+"/manifest.json", nil); res.StatusCode != 410 {
		t.Errorf("the deleted artifact's address = %d", res.StatusCode)
	}
	if res, _ := bot.do("GET", "/api/fs/labbook/vision/r1?stat", nil, "Authorization", writer); res.StatusCode != 404 {
		t.Errorf("its folder after deleting = %d", res.StatusCode)
	}
	if res, _ := bot.do("GET", "/a/"+other+"/manifest.json", nil); res.StatusCode != 200 {
		t.Errorf("the owner's artifact = %d", res.StatusCode)
	}
	if list := admin.json("GET", "/api/spaces", nil, 200)["spaces"].([]any); list[0].(map[string]any)["artifacts"].(float64) != 0 {
		t.Errorf("artifacts left in the space = %v", list)
	}
}

// A service is connected by one approval: it asks, the owner decides, and it
// collects its token once. No person carries the token.
// A key may say how long what it stores is kept. The date is fixed on each
// artifact when it is made; when it passes, the artifact and its folder go.
func TestKeeping(t *testing.T) {
	admin, bot, _ := start(t)
	made := admin.json("POST", "/api/spaces", map[string]any{"name": "labbook"}, 201)
	tokens := "/api/spaces/" + made["id"].(string) + "/tokens"
	admin.json("POST", tokens, map[string]any{"name": "bad", "access": "issue", "keepDays": -1}, 400)
	short := admin.json("POST", tokens, map[string]any{"name": "scratch", "access": "issue", "keepDays": 30}, 201)
	if short["keepDays"].(float64) != 30 {
		t.Errorf("key = %v", short)
	}
	forever := admin.json("POST", tokens, map[string]any{"name": "results", "access": "issue"}, 201)
	store := func(key map[string]any, folder string) map[string]any {
		t.Helper()
		auth := "Bearer " + key["token"].(string)
		res, body := bot.do("POST", "/api/uploads", strings.NewReader(`{"prefix":"labbook/`+folder+`"}`), "Content-Type", "application/json", "Authorization", auth)
		var ticket map[string]any
		json.Unmarshal(body, &ticket)
		if res.StatusCode != 201 {
			t.Fatalf("ticket = %d %s", res.StatusCode, body)
		}
		put := ticket["putUrl"].(string)
		put = put[strings.Index(put, "/u/"):]
		bot.do("PUT", put+"a.txt", strings.NewReader(folder))
		res, body = bot.do("POST", put+"finish", nil)
		var art map[string]any
		json.Unmarshal(body, &art)
		if res.StatusCode != 201 {
			t.Fatalf("finish = %d %s", res.StatusCode, body)
		}
		return art
	}
	temp, kept := store(short, "scratch-1"), store(forever, "final-1")
	until, err := time.Parse(time.RFC3339, temp["keptUntil"].(string))
	if err != nil || until.Before(time.Now().AddDate(0, 0, 29)) || until.After(time.Now().AddDate(0, 0, 31)) {
		t.Errorf("kept until = %v %v", temp["keptUntil"], err)
	}
	if _, has := kept["keptUntil"]; has {
		t.Errorf("a key without keeping must not date its artifacts: %v", kept)
	}
	ctx := context.Background()
	if n, err := lastApp.artifacts.Expire(ctx, time.Now().AddDate(0, 0, 29)); n != 0 || err != nil {
		t.Errorf("before the date: %d %v", n, err)
	}
	if n, err := lastApp.artifacts.Expire(ctx, time.Now().AddDate(0, 0, 31)); n != 1 || err != nil {
		t.Errorf("after the date: %d %v", n, err)
	}
	if res, _ := bot.do("GET", "/a/"+temp["id"].(string)+"/manifest.json", nil); res.StatusCode != 410 {
		t.Errorf("the dated artifact after its date = %d", res.StatusCode)
	}
	if res, _ := bot.do("GET", "/a/"+kept["id"].(string)+"/manifest.json", nil); res.StatusCode != 200 {
		t.Errorf("the artifact kept for good = %d", res.StatusCode)
	}
	admin.json("GET", "/api/fs/labbook/scratch-1?stat", nil, 404)
	admin.json("GET", "/api/fs/labbook/final-1?stat", nil, 200)
}

func TestConnectByApproval(t *testing.T) {
	admin, svc, _ := start(t)
	post := func(c *client, path, body string, auth ...string) (int, map[string]any) {
		res, raw := c.do("POST", path, strings.NewReader(body), append([]string{"Content-Type", "application/json"}, auth...)...)
		out := map[string]any{}
		json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}
	ask := func(body string) map[string]any {
		status, out := post(svc, "/api/connect/requests", body)
		if status != 201 {
			t.Fatalf("asking = %d %v", status, out)
		}
		return out
	}
	claim := func(req map[string]any) (int, map[string]any) {
		return post(svc, "/api/connect/requests/"+req["requestId"].(string)+"/token", `{"claimSecret":"`+req["claimSecret"].(string)+`"}`)
	}

	req := ask(`{"service":"labbook","space":"labbook","access":"issue","returnUrl":"https://labbook.example/settings?tab=storage"}`)
	id := req["requestId"].(string)
	if !strings.HasSuffix(req["approveUrl"].(string), "/connect/"+id) || len(req["code"].(string)) != 9 || req["intervalSeconds"] != float64(2) {
		t.Errorf("request = %v", req)
	}
	if status, out := claim(req); status != 200 || out["pending"] != true {
		t.Errorf("claim before approval = %d %v", status, out)
	}
	if status, _ := post(svc, "/api/connect/requests/"+id+"/token", `{"claimSecret":"wrong"}`); status != 404 {
		t.Errorf("claim with a wrong secret = %d", status)
	}
	// Only the owner sees and decides.
	if res, _ := svc.do("GET", "/api/connect/requests/"+id, nil); res.StatusCode != 401 {
		t.Errorf("a stranger reading the request = %d", res.StatusCode)
	}
	if status, _ := post(svc, "/api/connect/requests/"+id+"/approve", `{}`); status != 401 {
		t.Errorf("a stranger approving = %d", status)
	}
	view := admin.json("GET", "/api/connect/requests/"+id, nil, 200)
	if view["service"] != "labbook" || view["code"] != req["code"] || view["returnHost"] != "labbook.example" || view["spaceExists"] != false || view["claimSecret"] != nil {
		t.Errorf("what the owner sees = %v", view)
	}
	// The owner may grant less than was asked, never more.
	admin.json("POST", "/api/connect/requests/"+id+"/approve", map[string]any{"access": "write"}, 400)
	done := admin.json("POST", "/api/connect/requests/"+id+"/approve", map[string]any{"access": "publish", "quotaMB": 5, "expiresInDays": 30}, 200)
	if back := done["returnUrl"].(string); !strings.HasPrefix(back, "https://labbook.example/settings?") || !strings.Contains(back, "result=approved") ||
		!strings.Contains(back, "tab=storage") || strings.Contains(back, "cab_") || strings.Contains(back, req["claimSecret"].(string)) {
		t.Errorf("return address = %s", back)
	}
	admin.json("POST", "/api/connect/requests/"+id+"/approve", map[string]any{}, 409)

	status, got := claim(req)
	if status != 200 || got["space"] != "labbook" || got["access"] != "publish" || got["quotaBytes"] != float64(5<<20) || got["expiresAt"] == nil {
		t.Fatalf("claim = %d %v", status, got)
	}
	if status, _ := claim(req); status != 410 {
		t.Errorf("a second claim = %d", status)
	}
	// What it got is a token of that space and nothing more.
	token := "Bearer " + got["token"].(string)
	if res, body := svc.do("GET", "/api/me", nil, "Authorization", token); !strings.Contains(string(body), `"access":"publish"`) ||
		!strings.Contains(string(body), `"confined":true`) || !strings.Contains(string(body), `"expiresAt"`) {
		t.Errorf("me = %d %s", res.StatusCode, body)
	}
	spaces := admin.json("GET", "/api/spaces", nil, 200)["spaces"].([]any)
	if len(spaces) != 1 || spaces[0].(map[string]any)["name"] != "labbook" {
		t.Fatalf("spaces = %v", spaces)
	}

	// Connecting again adds a token to the same space.
	again := ask(`{"service":"labbook","space":"labbook"}`)
	if v := admin.json("GET", "/api/connect/requests/"+again["requestId"].(string), nil, 200); v["spaceExists"] != true || v["access"] != "issue" {
		t.Errorf("second request = %v", v)
	}
	admin.json("POST", "/api/connect/requests/"+again["requestId"].(string)+"/approve", map[string]any{}, 200)
	if status, got := claim(again); status != 200 || got["access"] != "issue" || got["expiresAt"] != nil {
		t.Errorf("second claim = %d %v", status, got)
	}
	if list := admin.json("GET", "/api/spaces/"+spaces[0].(map[string]any)["id"].(string)+"/tokens", nil, 200)["tokens"].([]any); len(list) != 2 {
		t.Errorf("tokens of the space = %v", list)
	}

	// Declined.
	no := ask(`{"service":"other"}`)
	if out := admin.json("POST", "/api/connect/requests/"+no["requestId"].(string)+"/deny", map[string]any{}, 200); out["returnUrl"] != "" {
		t.Errorf("deny = %v", out)
	}
	if status, _ := claim(no); status != 403 {
		t.Errorf("claim after a denial = %d", status)
	}

	// What is refused at the door, and how many may wait.
	for _, bad := range []string{`{}`, `{"service":"x","access":"all"}`, `{"service":"x","space":"a/b"}`,
		`{"service":"x","returnUrl":"http://evil.example/"}`, `{"service":"x","returnUrl":"javascript:alert(1)"}`} {
		if status, _ := post(svc, "/api/connect/requests", bad); status != 400 {
			t.Errorf("asking with %s = %d", bad, status)
		}
	}
	for i := 0; i < 5; i++ {
		ask(`{"service":"flood","returnUrl":"http://localhost:3000/back"}`)
	}
	if status, _ := post(svc, "/api/connect/requests", `{"service":"flood"}`); status != 429 {
		t.Errorf("a sixth waiting request = %d", status)
	}
}
