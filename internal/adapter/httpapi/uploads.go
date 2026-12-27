package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

func splitPath(p string) []string {
	var names []string
	for _, part := range strings.Split(p, "/") {
		if part != "" {
			names = append(names, part)
		}
	}
	return names
}

// issueUpload answers POST /api/uploads with a ticket for one new folder.
func (s *Server) issueUpload(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Prefix     string  `json:"prefix"`
		TTLSeconds float64 `json:"ttlSeconds"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	t, secret, err := s.Uploads.Issue(r.Context(), p, splitPath(in.Prefix), time.Duration(in.TTLSeconds*float64(time.Second)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	scheme := "http"
	if s.secure(r) {
		scheme = "https"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"ticket": secret, "putUrl": scheme + "://" + r.Host + "/u/" + secret + "/",
		"path": t.Path, "expiresAt": t.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// The ticket in the address is the whole credential and no cookie plays a
// part, so these may be called from any origin (a desktop app's window).
func ticketCORS(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "PUT, POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type")
	h.Set("Access-Control-Max-Age", "600")
	h.Set("Cache-Control", "no-store")
}

func (s *Server) ticketPreflight(w http.ResponseWriter, r *http.Request) {
	ticketCORS(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) ticketPut(w http.ResponseWriter, r *http.Request) {
	ticketCORS(w)
	n, err := s.Uploads.Put(r.Context(), r.PathValue("ticket"), pathNames(r), r.Body)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"name": n.Name.String(), "size": n.Size, "sha256": n.SHA256})
}

func (s *Server) ticketFinish(w http.ResponseWriter, r *http.Request) {
	ticketCORS(w)
	var in struct {
		Title   string             `json:"title"`
		Context []domain.Belonging `json:"context"`
	}
	if r.ContentLength != 0 && !readJSON(w, r, &in) {
		return
	}
	b, err := s.Uploads.Finish(r.Context(), r.PathValue("ticket"), in.Title, in.Context)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.toArtifact(r, b))
}
