// Package httpapi is the HTTP adapter: it turns requests into use case calls
// and results into JSON, files or zip streams. It establishes who the caller
// is; what the caller may do is decided by the use cases.
package httpapi

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

type Server struct {
	Auth    *usecase.Auth
	Library *usecase.Library
	Shares  *usecase.Shares
	Tokens  *usecase.Tokens
	// SignIn, when set, is where people log in; the password login is off.
	SignIn      port.SignIn
	Connect     *usecase.Connect
	Artifacts   *usecase.Artifacts
	Uploads     *usecase.Uploads
	Connections *usecase.Connections
	// Static is the built web app; nil serves the API only.
	Static fs.FS
	Log    *slog.Logger
	// Version is reported by /healthz, so a deploy can be checked.
	Version string
	// TrustProxy makes the server believe X-Forwarded-For / -Proto. Turn it on
	// only behind a reverse proxy that sets them.
	TrustProxy bool
}

const sessionCookie = "cabinet_session"

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": s.Version})
	})

	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("POST /api/setup", s.handleSetup)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /auth/login", s.signinStart)
	mux.HandleFunc("GET /auth/callback", s.signinCallback)

	mux.HandleFunc("GET /api/nodes/{id}", s.user(s.describe))
	mux.HandleFunc("GET /api/nodes/{id}/content", s.user(s.content))
	mux.HandleFunc("GET /api/archive", s.user(s.archive))
	mux.HandleFunc("GET /api/search", s.user(s.search))
	mux.HandleFunc("POST /api/nodes/{id}/folders", s.user(s.createFolder))
	mux.HandleFunc("POST /api/nodes/{id}/files", s.user(s.upload))
	mux.HandleFunc("PUT /api/nodes/{id}/files", s.user(s.upload))
	mux.HandleFunc("PATCH /api/nodes/{id}", s.user(s.patch))
	mux.HandleFunc("DELETE /api/nodes/{id}", s.user(s.trashOne))
	mux.HandleFunc("GET /api/usage", s.user(s.usage))

	// The same library addressed by path, for scripts and agents:
	// PUT /api/fs/reports/2026/q4.pdf
	mux.HandleFunc("GET /api/fs/{path...}", s.user(s.fsGet))
	mux.HandleFunc("PUT /api/fs/{path...}", s.user(s.fsPut))
	mux.HandleFunc("POST /api/fs/{path...}", s.user(s.fsMkdir))
	mux.HandleFunc("DELETE /api/fs/{path...}", s.user(s.fsDelete))

	mux.HandleFunc("GET /api/me", s.user(s.me))
	// Unconfined tokens are master keys; a connection's tokens are made and
	// listed with its space.
	mux.HandleFunc("GET /api/tokens", s.user(s.listTokens))
	mux.HandleFunc("POST /api/tokens", s.user(s.createToken))
	mux.HandleFunc("DELETE /api/tokens/{id}", s.user(s.revokeToken))

	mux.HandleFunc("GET /api/trash", s.user(s.listTrash))
	mux.HandleFunc("POST /api/trash", s.user(s.trashMany))
	mux.HandleFunc("DELETE /api/trash", s.user(s.emptyTrash))
	mux.HandleFunc("POST /api/trash/{id}/restore", s.user(s.restore))
	mux.HandleFunc("DELETE /api/trash/{id}", s.user(s.purge))

	mux.HandleFunc("GET /api/shares", s.user(s.listShares))
	mux.HandleFunc("POST /api/shares", s.user(s.createShare))
	mux.HandleFunc("DELETE /api/shares/{token}", s.user(s.revokeShare))

	// The same read handlers, entered through a share link.
	mux.HandleFunc("GET /api/s/{token}", s.shareInfo)
	mux.HandleFunc("POST /api/s/{token}/unlock", s.shareUnlock)
	mux.HandleFunc("GET /api/s/{token}/nodes/{id}", s.guest(s.describe, false))
	mux.HandleFunc("GET /api/s/{token}/nodes/{id}/content", s.guest(s.content, true))
	mux.HandleFunc("GET /api/s/{token}/archive", s.guest(s.archive, true))
	// A plain address for the shared file itself, or for a file inside a
	// shared folder by its path: /s/docs/raw/img/logo.png
	mux.HandleFunc("GET /s/{token}/raw", s.guest(s.shareRaw, true))
	mux.HandleFunc("GET /s/{token}/raw/{path...}", s.guest(s.shareRaw, true))

	// Artifacts: frozen copies, read by anyone who has the address.
	mux.HandleFunc("GET /api/spaces", s.user(s.listConnections))
	mux.HandleFunc("POST /api/spaces", s.user(s.createConnection))
	mux.HandleFunc("PATCH /api/spaces/{id}", s.user(s.updateConnection))
	mux.HandleFunc("GET /api/spaces/{id}/tokens", s.user(s.listConnectionTokens))
	mux.HandleFunc("POST /api/spaces/{id}/tokens", s.user(s.createConnectionToken))
	// Connecting a service by one approval instead of a carried token.
	mux.HandleFunc("POST /api/connect/requests", s.connectAsk)
	mux.HandleFunc("GET /api/connect/requests/{id}", s.user(s.connectShow))
	mux.HandleFunc("POST /api/connect/requests/{id}/approve", s.user(s.connectApprove))
	mux.HandleFunc("POST /api/connect/requests/{id}/deny", s.user(s.connectDeny))
	mux.HandleFunc("POST /api/connect/requests/{id}/token", s.connectClaim)
	mux.HandleFunc("GET /api/bundles", s.user(s.listArtifacts))
	mux.HandleFunc("POST /api/bundles", s.user(s.createArtifact))
	mux.HandleFunc("PATCH /api/bundles/{id}", s.user(s.describeArtifact))
	mux.HandleFunc("DELETE /api/bundles/{id}", s.user(s.deleteArtifact))
	mux.HandleFunc("GET /a/{id}", s.artifactPage)
	mux.HandleFunc("GET /a/{id}/manifest.json", s.artifactManifest)
	mux.HandleFunc("GET /a/{id}/raw/{path...}", s.artifactRaw)
	mux.HandleFunc("OPTIONS /a/{rest...}", s.artifactPreflight)

	// Upload tickets: add new files to one new folder, then freeze it.
	mux.HandleFunc("POST /api/uploads", s.user(s.issueUpload))
	mux.HandleFunc("PUT /u/{ticket}/{path...}", s.ticketPut)
	mux.HandleFunc("POST /u/{ticket}/finish", s.ticketFinish)
	mux.HandleFunc("OPTIONS /u/{rest...}", s.ticketPreflight)

	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})
	if s.Static != nil {
		mux.Handle("/", s.staticHandler())
	}

	// Browsers may not make state-changing requests to us from other sites.
	protect := http.NewCrossOriginProtection()
	// Ticket requests carry their credential in the address, not in a cookie,
	// so another origin cannot ride on a visitor's login through them.
	protect.AddInsecureBypassPattern("/u/")
	return protect.Handler(mux)
}

// handler is an endpoint that already knows who is calling.
type handler func(w http.ResponseWriter, r *http.Request, p domain.Principal)

// user resolves the caller from the session cookie.
func (s *Server) user(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A program sends its API token; a browser sends the session cookie.
		if bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			h(w, r, s.Tokens.Authenticate(r.Context(), strings.TrimSpace(bearer)))
			return
		}
		token := ""
		if c, err := r.Cookie(sessionCookie); err == nil {
			token = c.Value
		}
		h(w, r, s.Auth.Authenticate(r.Context(), token))
	}
}

// ---- JSON plumbing ----

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{"error": message, "code": code})
}

// fail maps a use case error to a response.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, code := http.StatusInternalServerError, "internal"
	switch {
	case errors.Is(err, domain.ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, domain.ErrPasswordRequired):
		status, code = http.StatusUnauthorized, "password_required"
	case errors.Is(err, domain.ErrUnauthenticated):
		status, code = http.StatusUnauthorized, "unauthenticated"
	case errors.Is(err, domain.ErrForbidden):
		status, code = http.StatusForbidden, "forbidden"
	case errors.Is(err, domain.ErrConflict):
		status, code = http.StatusConflict, "conflict"
	case errors.Is(err, domain.ErrInvalid):
		status, code = http.StatusBadRequest, "invalid"
	case errors.Is(err, domain.ErrGone):
		status, code = http.StatusGone, "gone"
	case errors.Is(err, domain.ErrSealed):
		status, code = http.StatusConflict, "sealed"
	case errors.Is(err, domain.ErrQuotaExceeded):
		status, code = http.StatusInsufficientStorage, "quota_exceeded"
	case errors.Is(err, domain.ErrTooLarge):
		status, code = http.StatusRequestEntityTooLarge, "too_large"
	case errors.Is(err, domain.ErrRateLimited):
		status, code = http.StatusTooManyRequests, "rate_limited"
	}
	message := err.Error()
	if status == http.StatusInternalServerError {
		// A client that went away mid-request is not a server fault.
		if r.Context().Err() == nil {
			s.Log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		message = "internal server error"
	} else if _, detail, ok := strings.Cut(message, ": "); ok {
		// Domain errors read "<kind>: <detail>"; show people the detail.
		message = detail
	}
	writeError(w, status, code, message)
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid", "malformed JSON body")
		return false
	}
	return true
}

// ---- request facts ----

// clientKey identifies the caller for rate limiting.
func (s *Server) clientKey(r *http.Request) string {
	if s.TrustProxy {
		// The right-most entry is the one our own proxy appended.
		parts := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
		if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Server) secure(r *http.Request) bool {
	return r.TLS != nil || s.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, name, value string, expires time.Time) {
	c := &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.secure(r),
		SameSite: http.SameSiteLaxMode,
		Expires:  expires,
	}
	if value == "" {
		c.MaxAge = -1
	}
	http.SetCookie(w, c)
}

// ---- session endpoints ----

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	setup, err := s.Auth.SetupRequired(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.user(func(w http.ResponseWriter, r *http.Request, p domain.Principal) {
		writeJSON(w, http.StatusOK, map[string]bool{"setupRequired": setup, "admin": p.IsAdmin(), "sso": s.SignIn != nil})
	})(w, r)
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Auth.Setup(r.Context(), in.Username, in.Password); err != nil {
		s.fail(w, r, err)
		return
	}
	s.login(w, r, in)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in credentials
	if !readJSON(w, r, &in) {
		return
	}
	s.login(w, r, in)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request, in credentials) {
	token, expires, err := s.Auth.Login(r.Context(), s.clientKey(r), in.Username, in.Password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setCookie(w, r, sessionCookie, token, expires)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.Auth.Logout(r.Context(), c.Value)
	}
	s.setCookie(w, r, sessionCookie, "", time.Unix(0, 0))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirect": s.signedOutAt(r)})
}

// ---- static web app ----

func (s *Server) staticHandler() http.Handler {
	files := http.FileServerFS(s.Static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "invalid", "method not allowed")
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(s.Static, name); name != "" && err == nil && !info.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				// Vite puts a content hash in these names.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
			return
		}
		// Every other path is a page of the single-page app.
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, s.Static, "index.html")
	})
}
