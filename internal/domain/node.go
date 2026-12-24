package domain

import "time"

type NodeID string

// RootID is the single root folder. It always exists.
const RootID NodeID = "root"

type Kind string

const (
	KindFolder Kind = "folder"
	KindFile   Kind = "file"
)

// Node is a file or folder in the tree. Where the bytes live is an opaque
// BlobKey; names and structure exist only here, so rename and move never
// touch storage.
type Node struct {
	ID          NodeID
	ParentID    NodeID // empty only for the root
	Name        Name
	Kind        Kind
	Size        int64
	ContentType string
	BlobKey     string
	SHA256      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	TrashedAt   *time.Time
	// SealedAt marks a file, or a folder with everything in it, as finished:
	// its content can no longer change, only be deleted whole.
	SealedAt *time.Time
}

func (n Node) IsFolder() bool { return n.Kind == KindFolder }
func (n Node) IsRoot() bool   { return n.ID == RootID }
