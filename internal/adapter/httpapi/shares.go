package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase"
)

type shareDTO struct {
	Token     string `json:"token"`
	NodeID    string `json:"nodeId"`
	NodeName  string `json:"nodeName"`
	NodeKind  string `json:"nodeKind"`
	Protected bool   `json:"protected"`
	Expired   bool   `json:"expired"`
	ExpiresAt *int64 `json:"expiresAt,omitempty"`
	CreatedAt int64  `json:"createdAt"`
	Downloads int64  `json:"downloads"`
}

func toShare(sh domain.Share, n domain.Node, expired bool) shareDTO {
	dto := shareDTO{
		Token:     sh.Token,
		NodeID:    string(sh.NodeID),
		NodeName:  n.Name.String(),
		NodeKind:  string(n.Kind),
		Protected: sh.Protected(),
		Expired:   expired,
		CreatedAt: sh.CreatedAt.UnixMilli(),
		Downloads: sh.Downloads,
	}
	if sh.ExpiresAt != nil {
		t := sh.ExpiresAt.UnixMilli()
		dto.ExpiresAt = &t
	}
	return dto
}

func (s *Server) listShares(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	infos, err := s.Shares.List(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]shareDTO, len(infos))
	for i, info := range infos {
		out[i] = toShare(info.Share, info.Node, info.Expired)
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": out})
}

func (s *Server) createShare(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		NodeID         string  `json:"nodeId"`
		Slug           string  `json:"slug"`
		Password       string  `json:"password"`
		ExpiresInHours float64 `json:"expiresInHours"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ttl := time.Duration(in.ExpiresInHours * float64(time.Hour))
	info, err := s.Shares.Create(r.Context(), p, usecase.NewShare{
		Node: domain.NodeID(in.NodeID), Slug: in.Slug, Password: in.Password, TTL: ttl,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toShare(info.Share, info.Node, false))
}

func (s *Server) revokeShare(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.Shares.Revoke(r.Context(), p, r.PathValue("token")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- the guest side ----

// grantCookie names the cookie that proves a protected share was unlocked:
// one per share, derived from its token.
func grantCookie(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "ss_grant_" + hex.EncodeToString(sum[:8])
}

func grantOf(r *http.Request) string {
	if c, err := r.Cookie(grantCookie(r.PathValue("token"))); err == nil {
		return c.Value
	}
	return ""
}

// guest runs a read handler as the holder of the share link in the URL.
func (s *Server) guest(h handler, countsAsDownload bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// A share link is the whole credential, so another site that has it
		// may fetch what it shares (an app previewing a linked figure). No
		// cookies travel on such a request: a password-protected share stays shut.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Content-Type, ETag, Last-Modified")
		token := r.PathValue("token")
		p, _, err := s.Shares.Enter(r.Context(), token, grantOf(r))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !countsAsDownload {
			h(w, r, p)
			return
		}
		sw := &statusWriter{ResponseWriter: w}
		h(sw, r, p)
		// Count what was actually served. A ranged request (video seeking, a
		// resumed download) is not a new download.
		if sw.status < 300 && r.Header.Get("Range") == "" {
			s.Shares.CountDownload(context.WithoutCancel(r.Context()), token)
		}
	}
}

// statusWriter remembers the response status.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// shareInfo tells the share page what it is looking at. A locked share
// reveals nothing but the fact that it needs a password.
func (s *Server) shareInfo(w http.ResponseWriter, r *http.Request) {
	p, share, err := s.Shares.Enter(r.Context(), r.PathValue("token"), grantOf(r))
	if errors.Is(err, domain.ErrPasswordRequired) {
		writeJSON(w, http.StatusOK, map[string]any{"protected": true, "unlocked": false})
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	listing, err := s.Library.Describe(r.Context(), p, share.NodeID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := map[string]any{
		"protected": share.Protected(),
		"unlocked":  true,
		"node":      toEntry(listing.Entry),
	}
	if share.ExpiresAt != nil {
		out["expiresAt"] = share.ExpiresAt.UnixMilli()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) shareUnlock(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	token := r.PathValue("token")
	grant, expires, err := s.Shares.Unlock(r.Context(), s.clientKey(r), token, in.Password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.setCookie(w, r, grantCookie(token), grant, expires)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
