package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase/port"
)

// Spaces gives each connected service a folder of its own to fill. What a
// service stores there as one meaningful whole is an artifact: a folder,
// frozen at an address.
type Spaces struct {
	Library *Library
	Spaces  port.SpaceRepository
	Bundles port.BundleRepository
	Nodes   port.NodeRepository
	Tokens  *Tokens
	Secrets port.Secrets
	Clock   port.Clock
}

type SpaceInfo struct {
	domain.Space
	UsedBytes    int64
	Artifacts    int
	LastActivity time.Time
}

// Create makes the space and the one credential its service needs: a token
// that reads, freezes, and hands out upload tickets inside the space only.
func (s *Spaces) Create(ctx context.Context, p domain.Principal, rawName string, quota int64) (domain.Space, string, error) {
	if err := requireOwner(p); err != nil {
		return domain.Space{}, "", err
	}
	if quota < 0 {
		return domain.Space{}, "", fmt.Errorf("%w: the limit cannot be negative", domain.ErrInvalid)
	}
	root, err := s.Library.CreateFolder(ctx, p, domain.RootID, strings.TrimSpace(rawName))
	if err != nil {
		return domain.Space{}, "", err
	}
	space := domain.Space{
		ID: s.Secrets.NewID(), Name: root.Name.String(), Root: root.ID,
		QuotaBytes: quota, CreatedAt: s.Clock.Now(),
	}
	if err := s.Spaces.Insert(ctx, space); err != nil {
		return domain.Space{}, "", err
	}
	_, secret, err := s.Tokens.Create(ctx, p, NewToken{
		Name: space.Name, ReadOnly: true, Publish: true, Issue: true, IssuePrefix: space.Name,
	})
	if err != nil {
		return domain.Space{}, "", err
	}
	return space, secret, nil
}

func (s *Spaces) List(ctx context.Context, p domain.Principal) ([]SpaceInfo, error) {
	if err := RequireWrite(p); err != nil {
		return nil, err
	}
	spaces, err := s.Spaces.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []SpaceInfo{}
	for _, sp := range spaces {
		nodes, err := s.Nodes.Subtree(ctx, sp.Root)
		if err != nil || len(nodes) == 0 || nodes[0].TrashedAt != nil {
			continue // its folder is gone; nothing to show
		}
		info := SpaceInfo{Space: sp, LastActivity: sp.CreatedAt}
		var live []domain.NodeID
		for _, n := range nodes {
			info.UsedBytes += n.Size
			if n.TrashedAt != nil {
				continue
			}
			live = append(live, n.ID)
			if n.ID != sp.Root && n.UpdatedAt.After(info.LastActivity) {
				info.LastActivity = n.UpdatedAt
			}
		}
		arts, err := s.Artifacts(ctx, live)
		if err != nil {
			return nil, err
		}
		info.Artifacts = len(arts)
		out = append(out, info)
	}
	return out, nil
}

func (s *Spaces) SetQuota(ctx context.Context, p domain.Principal, id string, quota int64) error {
	if err := requireOwner(p); err != nil {
		return err
	}
	if quota < 0 {
		return fmt.Errorf("%w: the limit cannot be negative", domain.ErrInvalid)
	}
	return s.Spaces.SetQuota(ctx, id, quota)
}

// Artifacts tells which of these nodes are artifacts: frozen from, and still
// identical to, what was frozen. The newest freeze of a node wins.
func (s *Spaces) Artifacts(ctx context.Context, nodes []domain.NodeID) (map[domain.NodeID]domain.Bundle, error) {
	out := map[domain.NodeID]domain.Bundle{}
	for len(nodes) > 0 {
		n := min(len(nodes), 500)
		found, err := s.Bundles.ByNodes(ctx, nodes[:n])
		if err != nil {
			return nil, err
		}
		for _, b := range found { // oldest first
			out[b.Node] = b
		}
		nodes = nodes[n:]
	}
	return out, nil
}

// At finds the space a listing lies in, if any, from its breadcrumb.
func (s *Spaces) At(ctx context.Context, path []domain.Node) (domain.Space, bool) {
	return s.Library.spaceOf(ctx, path)
}
