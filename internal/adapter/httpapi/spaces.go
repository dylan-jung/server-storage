package httpapi

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase"
)

type spaceDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	RootID       string `json:"rootId"`
	QuotaBytes   int64  `json:"quotaBytes"`
	UsedBytes    int64  `json:"usedBytes"`
	Artifacts    int    `json:"artifacts"`
	LastActivity int64  `json:"lastActivity,omitempty"`
	CreatedAt    int64  `json:"createdAt"`
}

func toSpace(s domain.Space) spaceDTO {
	return spaceDTO{
		ID: s.ID, Name: s.Name, RootID: string(s.Root),
		QuotaBytes: s.QuotaBytes, CreatedAt: s.CreatedAt.UnixMilli(),
	}
}

// artifactDTO is what a listing says about a folder that is an artifact.
type artifactDTO struct {
	ID          string         `json:"id"`
	URL         string         `json:"url"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Values      map[string]any `json:"values,omitempty"`
	Files       int            `json:"files"`
	Bytes       int64          `json:"bytes"`
	CreatedAt   int64          `json:"createdAt"`
}

func (s *Server) toArtifact(r *http.Request, b domain.Bundle) *artifactDTO {
	var m struct {
		Description string         `json:"description"`
		Metrics     map[string]any `json:"metrics"`
	}
	_ = json.Unmarshal(b.Manifest, &m)
	return &artifactDTO{
		ID: b.ID, URL: s.toBundle(r, b).URL, Title: b.Title, Description: m.Description,
		Values: m.Metrics, Files: b.Files, Bytes: b.Bytes, CreatedAt: b.CreatedAt.UnixMilli(),
	}
}

func (s *Server) listSpaces(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	infos, err := s.Spaces.List(r.Context(), p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]spaceDTO, len(infos))
	for i, in := range infos {
		out[i] = toSpace(in.Space)
		out[i].UsedBytes, out[i].Artifacts, out[i].LastActivity = in.UsedBytes, in.Artifacts, in.LastActivity.UnixMilli()
	}
	writeJSON(w, http.StatusOK, map[string]any{"spaces": out})
}

func (s *Server) createSpace(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Name    string  `json:"name"`
		QuotaMB float64 `json:"quotaMB"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	space, err := s.Spaces.Create(r.Context(), p, in.Name, int64(in.QuotaMB*1024*1024))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, toSpace(space))
}

func (s *Server) updateSpace(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		QuotaMB float64 `json:"quotaMB"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.Spaces.SetQuota(r.Context(), p, r.PathValue("id"), int64(in.QuotaMB*1024*1024)); err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// decorate adds what the owner's listing says beyond files and folders:
// which entries are artifacts, and which space the folder lies in.
func (s *Server) decorate(r *http.Request, p domain.Principal, listing usecase.Listing, node *nodeDTO, children []nodeDTO, out map[string]any) {
	if s.Spaces == nil || !p.IsAdmin() {
		return
	}
	ids := []domain.NodeID{listing.Node.ID}
	for _, c := range listing.Children {
		if c.Node.IsFolder() {
			ids = append(ids, c.Node.ID)
		}
	}
	arts, err := s.Spaces.Artifacts(r.Context(), ids)
	if err != nil {
		return
	}
	if b, ok := arts[listing.Node.ID]; ok {
		node.Artifact = s.toArtifact(r, b)
	}
	for i := range children {
		if b, ok := arts[domain.NodeID(children[i].ID)]; ok {
			children[i].Artifact = s.toArtifact(r, b)
		}
	}
	if space, ok := s.Spaces.At(r.Context(), listing.Path); ok {
		out["space"] = toSpace(space)
	}
}

func (s *Server) listSpaceTokens(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	recs, err := s.Spaces.TokensOf(r.Context(), p, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := make([]tokenDTO, len(recs))
	for i, t := range recs {
		out[i] = toToken(t, s.Tokens.Expired(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": out})
}

func (s *Server) createSpaceToken(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var in struct {
		Name          string  `json:"name"`
		Access        string  `json:"access"`
		ExpiresInDays float64 `json:"expiresInDays"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	rec, secret, err := s.Spaces.NewToken(r.Context(), p, r.PathValue("id"), in.Name, in.Access,
		time.Duration(in.ExpiresInDays*24*float64(time.Hour)))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	dto := toToken(rec, false)
	dto.Token = secret
	writeJSON(w, http.StatusCreated, dto)
}
