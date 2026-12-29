package domain

import (
	"fmt"
	"strings"
	"time"
)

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
	// Context says what the artifact belongs to where it came from. Unlike
	// the content it may be corrected later: names change, things move.
	Context []Belonging
	// StoredBy is the key that made it: the one that froze the folder, or
	// the one that handed out the upload ticket it came through.
	StoredBy Storer
	// KeptUntil, when set, is when the artifact is deleted with its files.
	// It is fixed when the artifact is made, from the key that stored it,
	// so changing or revoking the key later moves nothing.
	KeptUntil *time.Time
}

// A Belonging names one thing an artifact belongs to in the service that
// stored it: a project, a note, a meeting. The server gives the kinds no
// meaning; it shows the names and finds artifacts by the ids. Where an
// artifact is kept does not depend on it, so the service may rename and
// rearrange freely.
type Belonging struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ParseContext checks a context as given by a service.
func ParseContext(in []Belonging) ([]Belonging, error) {
	if len(in) > 8 {
		return nil, fmt.Errorf("%w: a context has at most 8 entries", ErrInvalid)
	}
	out := make([]Belonging, 0, len(in))
	for _, b := range in {
		b.Kind, b.ID, b.Name = strings.TrimSpace(b.Kind), strings.TrimSpace(b.ID), strings.TrimSpace(b.Name)
		if b.Kind == "" || b.ID == "" || len(b.Kind) > 40 || len(b.ID) > 200 || len(b.Name) > 200 {
			return nil, fmt.Errorf("%w: each context entry needs a kind and an id (and may have a name)", ErrInvalid)
		}
		out = append(out, b)
	}
	return out, nil
}

// A ArtifactFile is one file held by a artifact.
type ArtifactFile struct {
	Path        string
	BlobKey     string
	Size        int64
	SHA256      string
	ContentType string
}
