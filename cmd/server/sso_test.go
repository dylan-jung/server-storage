package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dylan-jung/cabinet/internal/infra/config"
)

// issuer is a stand-in for the sign-in service: it signs in whoever `as`
// names without asking, the way the real one does for a live session.
type issuer struct {
	srv   *httptest.Server
	key   *ecdsa.PrivateKey
	as    [2]string // sub, email
	codes map[string][2]string
	// break things on purpose
	alg, aud, nonce string
	unverified      bool
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newIssuer(t *testing.T) *issuer {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	is := &issuer{key: key, codes: map[string][2]string{}, alg: "ES256", aud: "cabinet"}
	mux := http.NewServeMux()
	is.srv = httptest.NewServer(mux)
	t.Cleanup(is.srv.Close)
	base := is.srv.URL
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": base, "authorization_endpoint": base + "/authorize",
			"token_endpoint": base + "/token", "jwks_uri": base + "/jwks", "end_session_endpoint": base + "/logout"})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "EC", "crv": "P-256", "kid": "k1",
			"x": b64(key.X.FillBytes(make([]byte, 32))), "y": b64(key.Y.FillBytes(make([]byte, 32)))}}})
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("client_id") != "cabinet" || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" || q.Get("scope") != "openid email" {
			http.Error(w, "bad request", 400)
			return
		}
		code := b64([]byte(q.Get("state")))[:12] + "c"
		is.codes[code] = [2]string{q.Get("nonce"), q.Get("code_challenge") + "|" + q.Get("redirect_uri")}
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {base}}.Encode(), 302)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		got, ok := is.codes[r.Form.Get("code")]
		delete(is.codes, r.Form.Get("code"))
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		if !ok || got[1] != b64(sum[:])+"|"+r.Form.Get("redirect_uri") || r.Form.Get("client_id") != "cabinet" {
			w.WriteHeader(400)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
			return
		}
		nonce := got[0]
		if is.nonce != "" {
			nonce = is.nonce
		}
		now := time.Now().Unix()
		head, _ := json.Marshal(map[string]string{"alg": is.alg, "kid": "k1", "typ": "JWT"})
		body, _ := json.Marshal(map[string]any{"iss": base, "sub": is.as[0], "aud": is.aud, "exp": now + 300, "iat": now,
			"auth_time": now, "nonce": nonce, "email": is.as[1], "email_verified": !is.unverified})
		signing := b64(head) + "." + b64(body)
		sum = sha256.Sum256([]byte(signing))
		rr, ss, _ := ecdsa.Sign(rand.Reader, key, sum[:])
		sig := append(rr.FillBytes(make([]byte, 32)), ss.FillBytes(make([]byte, 32))...)
		json.NewEncoder(w).Encode(map[string]string{"id_token": signing + "." + b64(sig), "access_token": "unused"})
	})
	return is
}

// With a sign-in service configured, that is the only way a person gets in,
// and only the one account named as the owner.
func TestSignInThroughService(t *testing.T) {
	is := newIssuer(t)
	dir := t.TempDir()
	a, err := compose(context.Background(), config.Config{
		DataDir: dir, DatabasePath: filepath.Join(dir, "storage.db"),
		SSOIssuer: is.srv.URL, SSOClientID: "cabinet", SSOOwnerEmail: "Owner@Example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(a.api(slog.New(slog.DiscardHandler)).Handler())
	t.Cleanup(func() { srv.Close(); a.close() })

	signIn := func(c *client, next string) (*http.Response, bool) {
		res, _ := c.do("GET", "/auth/login?next="+url.QueryEscape(next), nil)
		return res, c.json("GET", "/api/session", nil, 200)["admin"] == true
	}
	me := newClient(t, srv.URL)
	if s := me.json("GET", "/api/session", nil, 200); s["sso"] != true || s["setupRequired"] != false || s["admin"] != false {
		t.Fatalf("session before = %v", s)
	}
	// The password ways in are closed.
	me.json("POST", "/api/setup", map[string]string{"username": "admin", "password": "correct horse"}, 403)
	me.json("POST", "/api/login", map[string]string{"username": "admin", "password": "correct horse"}, 403)

	// Someone else's account is turned away, whatever it is.
	is.as = [2]string{"sub-stranger", "stranger@example.com"}
	if res, in := signIn(newClient(t, srv.URL), "/"); in || res.Request.URL.Query().Get("signin") != "not_owner" {
		t.Errorf("a stranger signing in: in=%v at %s", in, res.Request.URL)
	}
	// Tokens that do not check out are refused.
	is.as = [2]string{"sub-owner", "owner@example.com"}
	for what, breakIt := range map[string]func(){
		"another algorithm":   func() { is.alg = "HS256" },
		"another audience":    func() { is.aud = "labbook" },
		"another nonce":       func() { is.nonce = "replayed" },
		"an unverified email": func() { is.unverified = true },
	} {
		breakIt()
		if res, in := signIn(newClient(t, srv.URL), "/"); in || res.Request.URL.Query().Get("signin") != "failed" {
			t.Errorf("%s: in=%v at %s", what, in, res.Request.URL)
		}
		is.alg, is.aud, is.nonce, is.unverified = "ES256", "cabinet", "", false
	}

	// The owner gets in and lands where they were going.
	res, in := signIn(me, "/connect/abc?x=1")
	if !in || res.Request.URL.Path != "/connect/abc" || res.Request.URL.Query().Get("x") != "1" {
		t.Fatalf("the owner signing in: in=%v at %s", in, res.Request.URL)
	}
	me.json("GET", "/api/spaces", nil, 200)
	// A path that leaves this server is not followed.
	for _, next := range []string{"//evil.example/x", `/\evil.example`, "https://evil.example/"} {
		if res, _ := signIn(newClient(t, srv.URL), next); res.Request.URL.Host != strings.TrimPrefix(srv.URL, "http://") || res.Request.URL.Path != "/" {
			t.Errorf("next=%s ended at %s", next, res.Request.URL)
		}
	}
	// A callback this browser did not start is refused.
	if res, _ := newClient(t, srv.URL).do("GET", "/auth/callback?code=x&state=y", nil); res.Request.URL.Query().Get("signin") != "failed" {
		t.Errorf("a stray callback ended at %s", res.Request.URL)
	}

	// From then on the owner is that account, not whoever holds the address.
	is.as = [2]string{"sub-other", "owner@example.com"}
	if _, in := signIn(newClient(t, srv.URL), "/"); in {
		t.Error("the same address under another account got in")
	}
	is.as = [2]string{"sub-owner", "renamed@example.com"}
	if _, in := signIn(newClient(t, srv.URL), "/"); !in {
		t.Error("the owner's account under a new address was turned away")
	}

	// Logging out leaves through the service.
	out := me.json("POST", "/api/logout", nil, 200)
	if to, _ := url.Parse(out["redirect"].(string)); to.Path != "/logout" || to.Query().Get("client_id") != "cabinet" || to.Query().Get("post_logout_redirect_uri") != srv.URL+"/" {
		t.Errorf("logout goes to %v", out["redirect"])
	}
	if me.json("GET", "/api/session", nil, 200)["admin"] != false {
		t.Error("still signed in after logging out")
	}
}
