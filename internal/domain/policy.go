package domain

import "strings"

// A chain is a node followed by its ancestors: chain[0] is the node itself
// and the last element is the root.

// InTrash reports whether the node or any ancestor has been trashed.
func InTrash(chain []Node) bool {
	for _, n := range chain {
		if n.TrashedAt != nil {
			return true
		}
	}
	return false
}

// CanRead is the single read rule for every way into the system.
// Nothing is public by itself: besides the admin, the only readers are
// holders of a share link, and only inside what that link shares.
func CanRead(p Principal, chain []Node) bool {
	if len(chain) == 0 {
		return false
	}
	within := p.ShareRoot
	switch {
	case p.IsAdmin() && p.Scope == "":
		return true
	case p.IsAdmin():
		// A token of one service space: the owner's rights, inside it only.
		within = p.Scope
	case p.Kind != PrincipalShareGuest:
		return false
	}
	if InTrash(chain) {
		return false
	}
	for _, n := range chain {
		if n.ID == within {
			return true
		}
	}
	return false
}

// CanWrite covers every change anywhere in the library: upload, rename,
// move, trash, sharing. Only the owner's own login has it; a token belongs
// to a connection and is confined to that connection's space.
func CanWrite(p Principal) bool { return p.IsAdmin() && !p.ReadOnly && p.Scope == "" }

// MayWrite reports whether p may change anything at all; CanWriteIn decides
// for a given place.
func MayWrite(p Principal) bool { return p.IsAdmin() && !p.ReadOnly }

// CanWriteIn reports whether p may add to or change what lies at chain. A
// token confined to a space may do so inside the space only.
func CanWriteIn(p Principal, chain []Node) bool {
	if !MayWrite(p) || len(chain) == 0 {
		return false
	}
	if p.Scope == "" {
		return true
	}
	for _, n := range chain {
		if n.ID == p.Scope {
			return true
		}
	}
	return false
}

// CanAlter reports whether p may rename, move or delete the node itself. A
// confined token may not touch the folder it is confined to.
func CanAlter(p Principal, chain []Node) bool {
	return CanWriteIn(p, chain) && chain[0].ID != p.Scope
}

// Sealed reports whether the node or any ancestor has been sealed, and so
// may not change. A link to something sealed keeps meaning what it meant.
func Sealed(chain []Node) bool {
	for _, n := range chain {
		if n.SealedAt != nil {
			return true
		}
	}
	return false
}

// CanPublish reports whether p may freeze content into a artifact. That adds
// a public address but changes and removes nothing, so it can be granted
// to a caller that may not write.
func CanPublish(p Principal) bool {
	return MayWrite(p) || p.IsAdmin() && p.Publish
}

// CanIssue reports whether p may hand out an upload ticket for the path.
func CanIssue(p Principal, path []string) bool {
	if CanWrite(p) {
		return true
	}
	if !MayIssue(p) {
		return false
	}
	var prefix []string
	for _, part := range strings.Split(p.IssuePrefix, "/") {
		if part != "" {
			prefix = append(prefix, part)
		}
	}
	// Strictly below the prefix: the prefix folder itself is not a run.
	if len(path) <= len(prefix) {
		return false
	}
	for i, part := range prefix {
		if path[i] != part {
			return false
		}
	}
	return true
}

// Access levels of a caller, from narrowest to widest.
const (
	AccessRead    = "read"
	AccessPublish = "publish"
	AccessIssue   = "issue"
	AccessWrite   = "write"
)

// AccessLevel names what a set of token flags amounts to.
func AccessLevel(readOnly, publish, issue bool) string {
	switch {
	case !readOnly:
		return AccessWrite
	case publish && issue:
		return AccessIssue
	case publish:
		return AccessPublish
	}
	return AccessRead
}

// MayIssue reports whether p may hand out upload tickets at all; CanIssue
// decides for a given path.
func MayIssue(p Principal) bool {
	return MayWrite(p) || p.IsAdmin() && p.Issue
}
