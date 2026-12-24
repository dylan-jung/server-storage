package httpapi

import (
	"net/http"
	"strings"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase"
)

// pathNames splits the {path...} of a request into names; "" is the root.
func pathNames(r *http.Request) []string {
	var names []string
	for _, part := range strings.Split(r.PathValue("path"), "/") {
		if part != "" {
			names = append(names, part)
		}
	}
	return names
}

// fsGet serves a file's bytes, or describes a folder; ?zip downloads a folder
// whole and ?stat describes a file instead of sending it.
func (s *Server) fsGet(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	id, err := s.Library.Resolve(r.Context(), p, domain.RootID, pathNames(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	if q.Has("zip") {
		s.archiveNodes(w, r, p, []domain.NodeID{id})
		return
	}
	if !q.Has("stat") {
		listing, err := s.Library.Describe(r.Context(), p, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !listing.Node.IsFolder() {
			s.serveNode(w, r, p, id)
			return
		}
	}
	s.describeNode(w, r, p, id)
}

// fsPut stores the request body at the path, creating the folders on the way
// and replacing a file already there (?conflict=error|rename to do otherwise).
func (s *Server) fsPut(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	names := pathNames(r)
	if len(names) == 0 {
		writeError(w, http.StatusBadRequest, "invalid", "the path needs a file name")
		return
	}
	parent, err := s.Library.EnsureFolders(r.Context(), p, domain.RootID, names[:len(names)-1])
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	in := usecase.UploadInput{
		Parent:     parent,
		Name:       names[len(names)-1],
		Content:    r.Body,
		OnConflict: usecase.ConflictReplace,
	}
	if q.Has("conflict") {
		in.OnConflict = usecase.OnConflict(q.Get("conflict"))
	}
	if q.Has("expect") {
		expect := q.Get("expect")
		in.ExpectSHA = &expect
	}
	n, err := s.Library.Upload(r.Context(), p, in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toNode(n))
}

// fsMkdir makes the folder at the path and any missing parents; with ?seal it
// instead seals what is at the path.
func (s *Server) fsMkdir(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if r.URL.Query().Has("seal") {
		if err := requireWritable(p); err != nil {
			s.fail(w, r, err)
			return
		}
		id, err := s.Library.Resolve(r.Context(), p, domain.RootID, pathNames(r))
		if err == nil {
			_, err = s.Library.Seal(r.Context(), p, id)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
		s.describeNode(w, r, p, id)
		return
	}
	id, err := s.Library.EnsureFolders(r.Context(), p, domain.RootID, pathNames(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.describeNode(w, r, p, id)
}

// fsDelete moves what is at the path to the trash.
func (s *Server) fsDelete(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := requireWritable(p); err != nil {
		s.fail(w, r, err)
		return
	}
	id, err := s.Library.Resolve(r.Context(), p, domain.RootID, pathNames(r))
	if err == nil {
		err = s.Library.Trash(r.Context(), p, []domain.NodeID{id})
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// requireWritable answers a read-only caller before the path is looked up,
// so that the reply does not depend on whether the path exists.
func requireWritable(p domain.Principal) error {
	switch {
	case domain.CanWrite(p):
		return nil
	case p.Kind == domain.PrincipalAnonymous:
		return domain.ErrUnauthenticated
	}
	return domain.ErrForbidden
}

// ---- API tokens ----

func accessName(readOnly, publish, issue bool) string {
	switch {
	case !readOnly:
		return "write"
	case publish && issue:
		return "issue"
	case publish:
		return "publish"
	}
	return "read"
}

// me tells a caller whether its credential works and what it may do.
func (s *Server) me(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if !p.IsAdmin() {
		s.fail(w, r, domain.ErrUnauthenticated)
		return
	}
	via, name := "login", ""
	if p.ViaToken {
		via, name = "token", p.Label
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"via": via, "name": name, "access": accessName(p.ReadOnly, p.Publish, p.Issue),
		"canWrite": domain.CanWrite(p), "canPublish": domain.CanPublish(p),
		"canIssue": domain.CanWrite(p) || p.Issue, "uploadsBelow": p.IssuePrefix,
	})
}

type tokenDTO struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ReadOnly bool   `json:"readOnly"`
	Access   string `json:"access"` // read, publish, issue or write
	// UploadsBelow confines an issue token's upload tickets to this folder.
	UploadsBelow string `json:"uploadsBelow,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
	ExpiresAt    int64  `json:"expiresAt,omitempty"`
	LastUsedAt   int64  `json:"lastUsedAt,omitempty"`
	Expired      bool   `json:"expired"`
	// Token is present only in the reply that creates it.
	Token string `json:"token,omitempty"`
}

func toToken(t domain.APIToken, now time.Time) tokenDTO {
	dto := tokenDTO{ID: t.ID, Name: t.Name, ReadOnly: t.ReadOnly, Access: accessName(t.ReadOnly, t.Publish, t.Issue), UploadsBelow: t.IssuePrefix, CreatedAt: t.CreatedAt.UnixMilli(), Expired: t.Expired(now)}
	if t.ExpiresAt != nil {
		dto.ExpiresAt = t.ExpiresAt.UnixMilli()
	}
	if t.LastUsedAt != nil {
		dto.LastUsedAt = t.LastUsedAt.UnixMilli()
	}
	return dto
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	tokens, err := s.Tokens.List(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]tokenDTO, len(tokens))
	for i, t := range tokens {
		out[i] = toToken(t, time.Now())
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Name          string  `json:"name"`
		ReadOnly      bool    `json:"readOnly"`
		Access        string  `json:"access"`
		UploadsBelow  string  `json:"uploadsBelow"`
		ExpiresInDays float64 `json:"expiresInDays"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	switch in.Access {
	case "", "write":
	case "read", "publish", "issue":
		in.ReadOnly = true
	default:
		writeError(w, http.StatusBadRequest, "invalid", `access must be "read", "publish", "issue" or "write"`)
		return
	}
	rec, secret, err := s.Tokens.Create(r.Context(), p, usecase.NewToken{
		Name: in.Name, ReadOnly: in.ReadOnly, Publish: in.Access == "publish" || in.Access == "issue",
		Issue: in.Access == "issue", IssuePrefix: in.UploadsBelow, TTL: time.Duration(in.ExpiresInDays * 24 * float64(time.Hour)),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dto := toToken(rec, time.Now())
	dto.Token = secret
	writeJSON(w, http.StatusCreated, dto)
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.Tokens.Revoke(r.Context(), p, r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
