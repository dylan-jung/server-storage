package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

// Connections gives each connected service a folder of its own to fill. What a
// service stores there as one meaningful whole is an artifact: a folder,
// frozen at an address.
type Connections struct {
	Library     *Library
	Connections port.ConnectionRepository
	Artifacts   port.ArtifactRepository
	Nodes       port.NodeRepository
	Tokens      *Tokens
	Secrets     port.Secrets
	Clock       port.Clock
}

type ConnectionInfo struct {
	domain.Connection
	UsedBytes    int64
	Artifacts    int
	LastActivity time.Time
}

// Create makes the space. Its service gets in with tokens made by NewToken.
func (s *Connections) Create(ctx context.Context, p domain.Principal, rawName string, quota int64) (domain.Connection, error) {
	if err := requireOwner(p); err != nil {
		return domain.Connection{}, err
	}
	if quota < 0 {
		return domain.Connection{}, fmt.Errorf("%w: the limit cannot be negative", domain.ErrInvalid)
	}
	root, err := s.Library.CreateFolder(ctx, p, domain.RootID, strings.TrimSpace(rawName))
	if err != nil {
		return domain.Connection{}, err
	}
	space := domain.Connection{
		ID: s.Secrets.NewID(), Name: root.Name.String(), Root: root.ID,
		QuotaBytes: quota, CreatedAt: s.Clock.Now(),
	}
	return space, s.Connections.Insert(ctx, space)
}

func (s *Connections) byID(ctx context.Context, id string) (domain.Connection, error) {
	spaces, err := s.Connections.List(ctx)
	if err != nil {
		return domain.Connection{}, err
	}
	for _, sp := range spaces {
		if sp.ID == id {
			return sp, nil
		}
	}
	return domain.Connection{}, domain.ErrNotFound
}

// NewToken makes one more credential for a space. A service may hold
// several, each with its own rights and its own expiry: one that only
// reads, one that also freezes, one that also accepts uploads. Every one of
// them sees nothing outside the space.
func (s *Connections) NewToken(ctx context.Context, p domain.Principal, spaceID, name, access string, ttl time.Duration, keepDays int) (domain.APIToken, string, error) {
	if err := requireOwner(p); err != nil {
		return domain.APIToken{}, "", err
	}
	space, err := s.byID(ctx, spaceID)
	if err != nil {
		return domain.APIToken{}, "", err
	}
	in := NewToken{Name: name, ReadOnly: true, Scope: space.Root, IssuePrefix: space.Name, TTL: ttl, KeepDays: keepDays}
	switch access {
	case domain.AccessRead:
	case domain.AccessPublish:
		in.Publish = true
	case domain.AccessIssue:
		in.Publish, in.Issue = true, true
	case domain.AccessWrite:
		in.ReadOnly = false
	default:
		return domain.APIToken{}, "", fmt.Errorf(`%w: access must be "read", "publish", "issue" or "write"`, domain.ErrInvalid)
	}
	return s.Tokens.Create(ctx, p, in)
}

// TokensOf lists the credentials of one space.
func (s *Connections) TokensOf(ctx context.Context, p domain.Principal, spaceID string) ([]domain.APIToken, error) {
	if err := requireOwner(p); err != nil {
		return nil, err
	}
	space, err := s.byID(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	all, err := s.Tokens.Tokens.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []domain.APIToken{}
	for _, t := range all {
		if t.Scope == space.Root {
			out = append(out, t)
		}
	}
	return out, nil
}

func (s *Connections) List(ctx context.Context, p domain.Principal) ([]ConnectionInfo, error) {
	if err := RequireWrite(p); err != nil {
		return nil, err
	}
	spaces, err := s.Connections.List(ctx)
	if err != nil {
		return nil, err
	}
	out := []ConnectionInfo{}
	for _, sp := range spaces {
		nodes, err := s.Nodes.Subtree(ctx, sp.Root)
		if err != nil || len(nodes) == 0 || nodes[0].TrashedAt != nil {
			continue // its folder is gone; nothing to show
		}
		info := ConnectionInfo{Connection: sp, LastActivity: sp.CreatedAt}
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
		arts, err := s.ArtifactsAt(ctx, live)
		if err != nil {
			return nil, err
		}
		info.Artifacts = len(arts)
		out = append(out, info)
	}
	return out, nil
}

func (s *Connections) SetQuota(ctx context.Context, p domain.Principal, id string, quota int64) error {
	if err := requireOwner(p); err != nil {
		return err
	}
	if quota < 0 {
		return fmt.Errorf("%w: the limit cannot be negative", domain.ErrInvalid)
	}
	return s.Connections.SetQuota(ctx, id, quota)
}

// Artifacts tells which of these nodes are artifacts: frozen from, and still
// identical to, what was frozen. The newest freeze of a node wins.
func (s *Connections) ArtifactsAt(ctx context.Context, nodes []domain.NodeID) (map[domain.NodeID]domain.Artifact, error) {
	out := map[domain.NodeID]domain.Artifact{}
	for len(nodes) > 0 {
		n := min(len(nodes), 500)
		found, err := s.Artifacts.ByNodes(ctx, nodes[:n])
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
func (s *Connections) At(ctx context.Context, path []domain.Node) (domain.Connection, bool) {
	return s.Library.spaceOf(ctx, path)
}
