package domain

import "time"

// A Bundle is a frozen copy of a file or folder: it holds the content as it
// was when frozen and never changes. Anyone who has its id may read it, so
// the id is as unguessable as a share token.
type Bundle struct {
	ID    string
	Title string
	// Path is where the content was frozen from, for the owner's reference;
	// Node is the file or folder that was there.
	Path string
	Node NodeID
	// Digest identifies the whole content; freezing the same content again
	// returns the same bundle.
	Digest    string
	Manifest  []byte // JSON, complete
	Files     int
	Bytes     int64
	CreatedAt time.Time
	DeletedAt *time.Time
}

// A BundleFile is one file held by a bundle.
type BundleFile struct {
	Path        string
	BlobKey     string
	Size        int64
	SHA256      string
	ContentType string
}
