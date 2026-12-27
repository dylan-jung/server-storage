package domain

import "time"

// A Artifact is a frozen copy of a file or folder: it holds the content as it
// was when frozen and never changes. Anyone who has its id may read it, so
// the id is as unguessable as a share token.
type Artifact struct {
	ID    string
	Title string
	// Path is where the content was frozen from, for the owner's reference;
	// Node is the file or folder that was there.
	Path string
	Node NodeID
	// Digest identifies the whole content; freezing the same content again
	// returns the same artifact.
	Digest    string
	Manifest  []byte // JSON, complete
	Files     int
	Bytes     int64
	CreatedAt time.Time
	DeletedAt *time.Time
}

// A ArtifactFile is one file held by a artifact.
type ArtifactFile struct {
	Path        string
	BlobKey     string
	Size        int64
	SHA256      string
	ContentType string
}
