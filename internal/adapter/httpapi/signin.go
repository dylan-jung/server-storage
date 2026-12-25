package httpapi

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/dylan-jung/cabinet/internal/domain"
)

// signinCookie carries one sign-in attempt across the trip to the sign-in
// service and back: only the browser that started it can finish it.
const signinCookie = "cabinet_signin"

type signinState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Next     string `json:"p"`
}

func randomString() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// localPath returns next if it is a path inside this server, else "/".
// "//host" and "/\host" are read by browsers as another site.
func localPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n") {
		return "/"
	}
	if u, err := url.Parse(next); err != nil || u.Host != "" || u.Scheme != "" {
		return "/"
	}
	return next
}

func (s *Server) origin(r *http.Request) string {
	if s.secure(r) {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (s *Server) setSigninCookie(w http.ResponseWriter, r *http.Request, value string) {
	c := &http.Cookie{
		Name: signinCookie, Value: value, Path: "/auth", HttpOnly: true, Secure: s.secure(r),
		SameSite: http.SameSiteLaxMode, MaxAge: 600,
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// signinStart sends the browser to the sign-in service.
func (s *Server) signinStart(w http.ResponseWriter, r *http.Request) {
	next := localPath(r.URL.Query().Get("next"))
	if s.SignIn == nil {
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	st := signinState{State: randomString(), Nonce: randomString(), Verifier: randomString(), Next: next}
	sum := sha256.Sum256([]byte(st.Verifier))
	to, err := s.SignIn.AuthorizeURL(r.Context(), s.origin(r)+"/auth/callback", st.State, st.Nonce, base64.RawURLEncoding.EncodeToString(sum[:]))
	if err != nil {
		s.Log.Error("sign-in", "err", err)
		s.signinFailed(w, r, "unavailable")
		return
	}
	raw, _ := json.Marshal(st)
	s.setSigninCookie(w, r, base64.RawURLEncoding.EncodeToString(raw))
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// signinFailed returns to the app, which says why in words.
func (s *Server) signinFailed(w http.ResponseWriter, r *http.Request, why string) {
	s.setSigninCookie(w, r, "")
	http.Redirect(w, r, "/?signin="+why, http.StatusSeeOther)
}

// signinCallback finishes the attempt this browser started.
func (s *Server) signinCallback(w http.ResponseWriter, r *http.Request) {
	if s.SignIn == nil {
		http.NotFound(w, r)
		return
	}
	var st signinState
	if c, err := r.Cookie(signinCookie); err == nil {
		if raw, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil {
			_ = json.Unmarshal(raw, &st)
		}
	}
	q := r.URL.Query()
	if st.State == "" || subtle.ConstantTimeCompare([]byte(st.State), []byte(q.Get("state"))) != 1 || q.Get("code") == "" {
		s.signinFailed(w, r, "failed")
		return
	}
	who, err := s.SignIn.Exchange(r.Context(), q.Get("code"), st.Verifier, s.origin(r)+"/auth/callback", st.Nonce)
	if err != nil {
		s.Log.Warn("sign-in", "err", err)
		s.signinFailed(w, r, "failed")
		return
	}
	token, expires, err := s.Auth.LoginIdentity(r.Context(), who)
	if err != nil {
		why := "failed"
		if errors.Is(err, domain.ErrForbidden) {
			why = "not_owner"
		}
		s.Log.Warn("sign-in", "err", err, "email", who.Email)
		s.signinFailed(w, r, why)
		return
	}
	s.setSigninCookie(w, r, "")
	s.setCookie(w, r, sessionCookie, token, expires)
	http.Redirect(w, r, localPath(st.Next), http.StatusSeeOther)
}

// signedOutAt is where the browser should go after logging out here, so the
// sign-in service forgets the person too; empty when there is none.
func (s *Server) signedOutAt(r *http.Request) string {
	if s.SignIn == nil {
		return ""
	}
	return s.SignIn.LogoutURL(r.Context(), s.origin(r)+"/")
}
