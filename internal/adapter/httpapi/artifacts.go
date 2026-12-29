package httpapi

import (
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase"
)

type artifactDTO struct {
	ID          string `json:"id"`
	URL         string `json:"url"`
	ManifestURL string `json:"manifestUrl"`
	SHA256      string `json:"sha256"`
	CreatedAt   string `json:"createdAt"`
	Files       int    `json:"files"`
	Bytes       int64  `json:"bytes"`
	Title       string `json:"title"`
	Path        string `json:"path"`
	// Context is what the artifact belongs to, as its service said.
	Context []domain.Belonging `json:"context"`
	// StoredBy is the key it came in through; absent when the owner made it.
	StoredBy *domain.Storer `json:"storedBy,omitempty"`
	// KeptUntil is when it will be deleted; absent = kept for good.
	KeptUntil string `json:"keptUntil,omitempty"`
}

func storer(a domain.Artifact) *domain.Storer {
	if a.StoredBy == (domain.Storer{}) {
		return nil
	}
	return &a.StoredBy
}

func (s *Server) toArtifact(r *http.Request, b domain.Artifact) artifactDTO {
	scheme := "http"
	if s.secure(r) {
		scheme = "https"
	}
	base := scheme + "://" + r.Host + "/a/" + b.ID
	kept := ""
	if b.KeptUntil != nil {
		kept = b.KeptUntil.UTC().Format("2006-01-02T15:04:05Z")
	}
	return artifactDTO{
		KeptUntil: kept,
		ID:        b.ID, URL: base, ManifestURL: base + "/" + usecase.ManifestName, SHA256: b.Digest,
		CreatedAt: b.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), Files: b.Files, Bytes: b.Bytes,
		Title: b.Title, Path: b.Path, Context: append([]domain.Belonging{}, b.Context...), StoredBy: storer(b),
	}
}

func (s *Server) createArtifact(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Path    string             `json:"path"`
		Title   string             `json:"title"`
		Context []domain.Belonging `json:"context"`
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
	b, created, err := s.Artifacts.Freeze(r.Context(), p, usecase.NewArtifact{Path: names, Title: in.Title, Context: in.Context})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, s.toArtifact(r, b))
}

func (s *Server) listArtifacts(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	artifacts, err := s.Artifacts.List(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// ?context=<id> keeps the artifacts that belong to the thing with that id.
	want := r.URL.Query().Get("context")
	out := []artifactDTO{}
	for _, b := range artifacts {
		keep := want == ""
		for _, c := range b.Context {
			keep = keep || c.ID == want
		}
		if keep {
			out = append(out, s.toArtifact(r, b))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bundles": out})
}

// describeArtifact corrects what an artifact belongs to; its content stays.
func (s *Server) describeArtifact(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Context []domain.Belonging `json:"context"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	a, err := s.Artifacts.Describe(r.Context(), p, r.PathValue("id"), in.Context)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, s.toArtifact(r, a))
}

func (s *Server) deleteArtifact(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	// ?files also moves the folder it was frozen from to the trash.
	if err := s.Artifacts.Delete(r.Context(), p, r.PathValue("id"), r.URL.Query().Has("files")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// A artifact never changes and its id is the only credential, so any site may
// read it and any cache may keep it for good.
func openToAll(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Range, If-None-Match, If-Range")
	h.Set("Access-Control-Expose-Headers", "Content-Length, Content-Range, Content-Type, ETag, Accept-Ranges")
	h.Set("Access-Control-Max-Age", "86400")
}

func (s *Server) artifactPreflight(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) artifactManifest(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	b, err := s.Artifacts.Get(r.Context(), r.PathValue("id"))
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

func (s *Server) artifactRaw(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	b, f, open, err := s.Artifacts.Open(r.Context(), r.PathValue("id"), r.PathValue("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	base, _, _ := mime.ParseMediaType(f.ContentType)
	for _, t := range activeTypes {
		if base == t {
			// Opened directly this would be a page of our site. Its scripts
			// may run, since a chart is often a page that draws itself, but
			// without an origin: they cannot read this site's cookies or
			// storage, and a request they send here goes without the login.
			// No forms, pop-ups or leaving the tab; saving a file is allowed.
			h.Set("Content-Security-Policy", "sandbox allow-scripts allow-downloads")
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

// artifactPage is the address people open. The page itself is the web app;
// the status tells programs whether the artifact is there.
func (s *Server) artifactPage(w http.ResponseWriter, r *http.Request) {
	openToAll(w)
	status := http.StatusOK
	if _, err := s.Artifacts.Get(r.Context(), r.PathValue("id")); err != nil {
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
