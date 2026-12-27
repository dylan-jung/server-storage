package httpapi

import (
	"net/http"
	"strings"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase"
)

type nodeDTO struct {
	ID          string           `json:"id"`
	ParentID    string           `json:"parentId"`
	Name        string           `json:"name"`
	Kind        string           `json:"kind"`
	Size        int64            `json:"size"`
	ContentType string           `json:"contentType,omitempty"`
	SHA256      string           `json:"sha256,omitempty"`
	Shares      int              `json:"shares"`
	Location    string           `json:"location,omitempty"`
	CreatedAt   int64            `json:"createdAt"`
	UpdatedAt   int64            `json:"updatedAt"`
	TrashedAt   *int64           `json:"trashedAt,omitempty"`
	SealedAt    *int64           `json:"sealedAt,omitempty"`
	Artifact    *artifactSummary `json:"artifact,omitempty"`
}

func toNode(n domain.Node) nodeDTO {
	dto := nodeDTO{
		ID:          string(n.ID),
		ParentID:    string(n.ParentID),
		Name:        n.Name.String(),
		Kind:        string(n.Kind),
		Size:        n.Size,
		ContentType: n.ContentType,
		SHA256:      n.SHA256,
		CreatedAt:   n.CreatedAt.UnixMilli(),
		UpdatedAt:   n.UpdatedAt.UnixMilli(),
	}
	if n.TrashedAt != nil {
		t := n.TrashedAt.UnixMilli()
		dto.TrashedAt = &t
	}
	if n.SealedAt != nil {
		t := n.SealedAt.UnixMilli()
		dto.SealedAt = &t
	}
	return dto
}

func toEntry(e usecase.Entry) nodeDTO {
	dto := toNode(e.Node)
	dto.Shares = e.Shares
	dto.Location = e.Location
	return dto
}

func toNodes(nodes []domain.Node) []nodeDTO {
	out := make([]nodeDTO, len(nodes))
	for i, n := range nodes {
		out[i] = toNode(n)
	}
	return out
}

func toEntries(entries []usecase.Entry) []nodeDTO {
	out := make([]nodeDTO, len(entries))
	for i, e := range entries {
		out[i] = toEntry(e)
	}
	return out
}

type crumb struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func nodeID(r *http.Request) domain.NodeID { return domain.NodeID(r.PathValue("id")) }

func (s *Server) describe(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	s.describeNode(w, r, p, nodeID(r))
}

func (s *Server) describeNode(w http.ResponseWriter, r *http.Request, p domain.Principal, id domain.NodeID) {
	listing, err := s.Library.Describe(r.Context(), p, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	path := make([]crumb, len(listing.Path))
	for i, n := range listing.Path {
		path[i] = crumb{ID: string(n.ID), Name: n.Name.String()}
	}
	node, children := toEntry(listing.Entry), toEntries(listing.Children)
	out := map[string]any{"path": path}
	s.decorate(r, p, listing, &node, children, out)
	out["node"] = node
	if listing.Children != nil {
		out["children"] = children
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) createFolder(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	n, err := s.Library.CreateFolder(r.Context(), p, nodeID(r), in.Name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toNode(n))
}

// upload takes the file as the raw request body, which streams straight to
// storage and works with a plain `curl -T`:
//
//	POST /api/nodes/{folder}/files?name=report.pdf&conflict=rename
func (s *Server) upload(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	q := r.URL.Query()
	in := usecase.UploadInput{
		Parent:     nodeID(r),
		Name:       q.Get("name"),
		Content:    r.Body,
		OnConflict: usecase.OnConflict(q.Get("conflict")),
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

func (s *Server) patch(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Name     *string `json:"name"`
		ParentID *string `json:"parentId"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	patch := usecase.Patch{Name: in.Name}
	if in.ParentID != nil {
		parent := domain.NodeID(*in.ParentID)
		patch.Parent = &parent
	}
	n, err := s.Library.Update(r.Context(), p, nodeID(r), patch)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toNode(n))
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	found, err := s.Library.Search(r.Context(), p, r.URL.Query().Get("q"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": toEntries(found)})
}

func (s *Server) usage(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	u, err := s.Library.Usage(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"files": u.Files, "bytes": u.Bytes, "quota": u.Quota})
}

// ---- trash ----

func (s *Server) trashOne(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.Library.Trash(r.Context(), p, []domain.NodeID{nodeID(r)}); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) trashMany(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	ids := make([]domain.NodeID, len(in.IDs))
	for i, id := range in.IDs {
		ids[i] = domain.NodeID(id)
	}
	if err := s.Library.Trash(r.Context(), p, ids); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listTrash(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	nodes, err := s.Library.ListTrash(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": toNodes(nodes)})
}

func (s *Server) restore(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	n, err := s.Library.Restore(r.Context(), p, nodeID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, toNode(n))
}

func (s *Server) purge(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.Library.Purge(r.Context(), p, nodeID(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) emptyTrash(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	if err := s.Library.EmptyTrash(r.Context(), p); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func splitIDs(raw string) []domain.NodeID {
	var ids []domain.NodeID
	for _, part := range strings.Split(raw, ",") {
		if part = strings.TrimSpace(part); part != "" {
			ids = append(ids, domain.NodeID(part))
		}
	}
	return ids
}
