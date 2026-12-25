// Package oidc signs people in through an OpenID Connect issuer: the
// authorization code flow with PKCE, as a public client. It checks the ID
// token itself and keeps nothing else the issuer returns.
package oidc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

const (
	keysFor = time.Hour
	leeway  = time.Minute
)

type Client struct {
	Issuer   string
	ClientID string
	HTTP     *http.Client
	Now      func() time.Time

	mu      sync.Mutex
	conf    *discovery
	keys    map[string]*ecdsa.PublicKey
	keysAt  time.Time
	refetch time.Time
}

type discovery struct {
	Issuer    string `json:"issuer"`
	Authorize string `json:"authorization_endpoint"`
	Token     string `json:"token_endpoint"`
	JWKS      string `json:"jwks_uri"`
	Logout    string `json:"end_session_endpoint"`
}

func New(issuer, clientID string) *Client {
	return &Client{
		Issuer: strings.TrimRight(issuer, "/"), ClientID: clientID,
		HTTP: &http.Client{Timeout: 10 * time.Second}, Now: time.Now,
	}
}

func (c *Client) getJSON(ctx context.Context, addr string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %d", addr, res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(v)
}

// discover reads where the issuer's endpoints are, once.
func (c *Client) discover(ctx context.Context) (*discovery, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conf != nil {
		return c.conf, nil
	}
	var d discovery
	if err := c.getJSON(ctx, c.Issuer+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("sign-in service: %w", err)
	}
	if d.Issuer != c.Issuer || d.Authorize == "" || d.Token == "" || d.JWKS == "" {
		return nil, fmt.Errorf("sign-in service: its configuration names issuer %q, expected %q", d.Issuer, c.Issuer)
	}
	c.conf = &d
	return c.conf, nil
}

// AuthorizeURL is where the browser goes to sign in. challenge is the S256
// PKCE challenge of the verifier later given to Exchange.
func (c *Client) AuthorizeURL(ctx context.Context, redirectURI, state, nonce, challenge string) (string, error) {
	d, err := c.discover(ctx)
	if err != nil {
		return "", err
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {c.ClientID}, "redirect_uri": {redirectURI},
		"scope": {"openid email"}, "state": {state}, "nonce": {nonce},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
	return d.Authorize + "?" + q.Encode(), nil
}

// LogoutURL ends the session at the issuer and comes back to returnTo. It is
// empty when the issuer offers no such address.
func (c *Client) LogoutURL(ctx context.Context, returnTo string) string {
	d, err := c.discover(ctx)
	if err != nil || d.Logout == "" {
		return ""
	}
	return d.Logout + "?" + url.Values{"client_id": {c.ClientID}, "post_logout_redirect_uri": {returnTo}}.Encode()
}

// Exchange trades the code for an ID token and returns who it names, after
// checking everything about the token.
func (c *Client) Exchange(ctx context.Context, code, verifier, redirectURI, nonce string) (domain.Identity, error) {
	d, err := c.discover(ctx)
	if err != nil {
		return domain.Identity{}, err
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI},
		"client_id": {c.ClientID}, "code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return domain.Identity{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return domain.Identity{}, fmt.Errorf("sign-in service: %w", err)
	}
	defer res.Body.Close()
	var out struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out)
	if res.StatusCode != http.StatusOK || out.IDToken == "" {
		return domain.Identity{}, fmt.Errorf("%w: the sign-in service refused the code (%d %s)", domain.ErrUnauthenticated, res.StatusCode, out.Error)
	}
	return c.verify(ctx, d, out.IDToken, nonce)
}

type claims struct {
	Iss           string `json:"iss"`
	Sub           string `json:"sub"`
	Aud           any    `json:"aud"`
	Exp           int64  `json:"exp"`
	Iat           int64  `json:"iat"`
	AuthTime      int64  `json:"auth_time"`
	Nonce         string `json:"nonce"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
}

var errToken = fmt.Errorf("%w: the sign-in service returned a token that does not check out", domain.ErrUnauthenticated)

func (c *Client) verify(ctx context.Context, d *discovery, token, nonce string) (domain.Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return domain.Identity{}, errToken
	}
	var head struct{ Alg, Kid string }
	var cl claims
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if decode(parts[0], &head) != nil || decode(parts[1], &cl) != nil || err != nil {
		return domain.Identity{}, errToken
	}
	// One algorithm, named here and not by the token.
	if head.Alg != "ES256" || len(sig) != 64 {
		return domain.Identity{}, errToken
	}
	key, err := c.key(ctx, d, head.Kid)
	if err != nil {
		return domain.Identity{}, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(key, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return domain.Identity{}, errToken
	}
	now := c.Now()
	aud, _ := cl.Aud.(string)
	switch {
	case cl.Iss != c.Issuer, aud != c.ClientID, cl.Sub == "",
		now.After(time.Unix(cl.Exp, 0).Add(leeway)), time.Unix(cl.Iat, 0).After(now.Add(leeway)),
		nonce == "" || cl.Nonce != nonce, !cl.EmailVerified || cl.Email == "":
		return domain.Identity{}, errToken
	}
	return domain.Identity{Subject: cl.Sub, Email: strings.ToLower(cl.Email), AuthTime: time.Unix(cl.AuthTime, 0)}, nil
}

func decode(part string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// key returns the issuer's key with this id. Keys are remembered for a
// while; an id not seen before makes it ask again, but not more often than
// every few seconds, so bad tokens cannot make us hammer the issuer.
func (c *Client) key(ctx context.Context, d *discovery, kid string) (*ecdsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.Now()
	if k, ok := c.keys[kid]; ok && now.Sub(c.keysAt) < keysFor {
		return k, nil
	}
	if now.Before(c.refetch) {
		return nil, errToken
	}
	c.refetch = now.Add(5 * time.Second)
	var set struct {
		Keys []struct{ Kty, Crv, Kid, X, Y string }
	}
	if err := c.getJSON(ctx, d.JWKS, &set); err != nil {
		return nil, fmt.Errorf("sign-in service: %w", err)
	}
	keys := map[string]*ecdsa.PublicKey{}
	for _, k := range set.Keys {
		x, errX := base64.RawURLEncoding.DecodeString(k.X)
		y, errY := base64.RawURLEncoding.DecodeString(k.Y)
		if k.Kty != "EC" || k.Crv != "P-256" || errX != nil || errY != nil {
			continue
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if pub.Curve.IsOnCurve(pub.X, pub.Y) {
			keys[k.Kid] = pub
		}
	}
	c.keys, c.keysAt = keys, now
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, errors.Join(errToken)
}
