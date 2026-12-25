package httpapi

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase"
)

// connectAsk is open to anyone: it only records a wish for the owner to see.
func (s *Server) connectAsk(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Service   string `json:"service"`
		Space     string `json:"space"`
		Access    string `json:"access"`
		ReturnURL string `json:"returnUrl"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.ReturnURL != "" {
		if err := checkReturnURL(in.ReturnURL); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	req, secret, err := s.Connect.Ask(r.Context(), usecase.ConnectAsk{
		Service: in.Service, Space: in.Space, Access: in.Access, ReturnURL: in.ReturnURL, From: s.clientKey(r),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	scheme := "http"
	if s.secure(r) {
		scheme = "https"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"requestId": req.ID, "approveUrl": scheme + "://" + r.Host + "/connect/" + req.ID,
		"claimSecret": secret, "code": req.Code,
		"expiresAt": req.ExpiresAt.UTC().Format(time.RFC3339), "intervalSeconds": 2,
	})
}

// checkReturnURL accepts https anywhere and plain http on this machine only.
func checkReturnURL(raw string) error {
	u, err := url.Parse(raw)
	local := err == nil && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")
	if err != nil || u.Host == "" || u.User != nil || len(raw) > 500 || !(u.Scheme == "https" || u.Scheme == "http" && local) {
		return fmt.Errorf("%w: returnUrl must be an https address", domain.ErrInvalid)
	}
	return nil
}

func (s *Server) connectShow(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	v, err := s.Connect.Show(r.Context(), p, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	host := ""
	if u, err := url.Parse(v.ReturnURL); err == nil {
		host = u.Host
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": v.ID, "service": v.Service, "space": v.Space, "access": v.Access, "code": v.Code,
		"from": v.From, "returnHost": host, "state": v.State, "spaceExists": v.SpaceExists,
		"createdAt": v.CreatedAt.UnixMilli(), "expiresAt": v.ExpiresAt.UnixMilli(),
	})
}

// back is where the person goes after deciding. It carries the outcome and
// nothing that opens anything.
func back(req domain.ConnectRequest, result string) string {
	u, err := url.Parse(req.ReturnURL)
	if req.ReturnURL == "" || err != nil {
		return ""
	}
	q := u.Query()
	q.Set("requestId", req.ID)
	q.Set("result", result)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Server) connectApprove(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Space         string  `json:"space"`
		QuotaMB       float64 `json:"quotaMB"`
		Access        string  `json:"access"`
		ExpiresInDays float64 `json:"expiresInDays"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	req, err := s.Connect.Approve(r.Context(), p, r.PathValue("id"), usecase.ConnectGrant{
		Space: in.Space, QuotaBytes: int64(in.QuotaMB * 1024 * 1024), Access: in.Access,
		TokenTTL: time.Duration(in.ExpiresInDays * 24 * float64(time.Hour)),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"returnUrl": back(req, "approved")})
}

func (s *Server) connectDeny(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	req, err := s.Connect.Deny(r.Context(), p, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"returnUrl": back(req, "denied")})
}

// connectClaim is how the service collects its token: once, with the secret
// it was given when it asked.
func (s *Server) connectClaim(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClaimSecret string `json:"claimSecret"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	got, pending, err := s.Connect.Claim(r.Context(), r.PathValue("id"), in.ClaimSecret)
	switch {
	case err != nil:
		s.fail(w, r, err)
	case pending:
		writeJSON(w, http.StatusOK, map[string]any{"pending": true})
	default:
		out := map[string]any{
			"token": got.Token, "space": got.Space.Name, "quotaBytes": got.Space.QuotaBytes,
			"access": domain.AccessLevel(got.Rec.ReadOnly, got.Rec.Publish, got.Rec.Issue),
		}
		if got.Rec.ExpiresAt != nil {
			out["expiresAt"] = got.Rec.ExpiresAt.UTC().Format(time.RFC3339)
		}
		writeJSON(w, http.StatusOK, out)
	}
}
