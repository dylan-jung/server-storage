package httpapi

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase"
)

type bundleDTO struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	ManifestURL string `json:"manifestUrl"`
	SHA256      string `json:"sha256"`
	CreatedAt   string `json:"createdAt"`
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`
	Title       string `json:"title"`
	Path        string `json:"path"`
}

func (s *Server) toBundle(r *http.Request, b domain.Bundle) bundleDTO {
	scheme := "http"
	if s.secure(r) {
		scheme = "https"
	}
	base := scheme + "://" + r.Host + "/a/" + b.ID
	return bundleDTO{
		ID: b.ID, URL: base, ManifestURL: base + "/" + usecase.ManifestName, SHA256: b.Digest,
		CreatedAt: b.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), Files: b.Files, Bytes: b.Bytes,
		Title: b.Title, Path: b.Path,
	}
}

func (s *Server) createBundle(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Path  string `json:"path"`
		Title string `json:"title"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	var names []string
	for _, part := range strings.Split(in.Path, "/") {
		if part != "" {
			names = append(names, part)
		}
	}
	b, created, err := s.Bundles.Freeze(r.Context(), p, usecase.NewBundle{Path: names, Title: in.Title})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, s.toBundle(r, b))
}

func (s *Server) listBundles(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	bundles, err := s.Bundles.List(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]bundleDTO, len(bundles))
	for i, b := range bundles {
		out[i] = s.toBundle(r, b)
	}
	writeJSON(w, http.StatusOK, map[string]any{"bundles": out})
}

func (s *Server) deleteBundle(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.Bundles.Delete(r.Context(), p, r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// A bundle never changes and its id is the only credential, so any site may
// read it and any cache may keep it for good.
func openToAll(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Range, If-None-Match, If-Range")
	h.Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Content-Type, ETag, Accept-Ranges")
	h.Set("Access-Control-Max-Age", "86400")
}

func (s *Server) bundlePreflight(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) bundleManifest(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	b, err := s.Bundles.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("ETag", `"`+b.Digest+`"`)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", b.CreatedAt, strings.NewReader(string(b.Manifest)))
}

func (s *Server) bundleRaw(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	b, f, open, err := s.Bundles.Open(r.Context(), r.PathValue("id"), r.PathValue("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	base, _, _ := mime.ParseMediaType(f.ContentType)
	for _, t := range activeTypes {
		if base == t {
			// Opened directly this would be a page of our site; give it no
			// origin and no scripts. An <img> of an svg is unaffected.
			h.Set("Content-Security-Policy", "sandbox")
		}
	}
	kind := "inline"
	if r.URL.Query().Has("download") {
		kind = "attachment"
	}
	h.Set("Content-Disposition", disposition(kind, path.Base(f.Path)))
	h.Set("Content-Type", f.ContentType)
	h.Set("ETag", `"`+f.SHA256+`"`)
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	body := &blobSeeker{ctx: r.Context(), open: open, size: f.Size}
	defer body.Close()
	http.ServeContent(w, r, "", b.CreatedAt, body)
}

// bundlePage is the address people open. The page itself is the web app;
// the status tells programs whether the bundle is there.
func (s *Server) bundlePage(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	status := http.StatusOK
	if _, err := s.Bundles.Get(r.Context(), r.PathValue("id")); err != nil {
		switch {
		case err == domain.ErrGone:
			status = http.StatusGone
		case err == domain.ErrNotFound:
			status = http.StatusNotFound
		default:
			s.fail(w, r, err)
			return
		}
		if s.Static == nil || !strings.Contains(r.Header.Get("Accept"), "text/html") {
			s.fail(w, r, err)
			return
		}
	}
	if s.Static == nil {
		http.Redirect(w, r, "/a/"+url.PathEscape(r.PathValue("id"))+"/"+usecase.ManifestName, http.StatusFound)
		return
	}
	page, err := s.Static.Open("index.html")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer page.Close()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, page)
	}
}
