package usecase

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
	"github.com/dylan-jung/cabinet/internal/usecase/port"
)

const (
	// ManifestName is the file in a folder that describes its contents, and
	// the name the finished manifest is served under.
	ManifestName   = "manifest.json"
	ManifestSchema = "labbook-artifact/1"
	maxManifest    = 1 << 20
)

// Artifacts freezes files and folders into copies that never change.
type Artifacts struct {
	Library   *Library
	Artifacts port.ArtifactRepository
	// Connections says where the spaces are: an artifact is made only
	// inside one.
	Connections port.ConnectionRepository
	Refs        port.BlobRefs
	Blobs       port.BlobStore
	Secrets     port.Secrets
	Clock       port.Clock
}

type NewArtifact struct {
	Path  []string // from the root of the library
	Title string
	// Context, when given, says what the artifact belongs to.
	Context []domain.Belonging
	// StoredBy, when set, is recorded instead of the caller's own key: a
	// ticket is finished by nobody in particular, on behalf of its issuer.
	StoredBy *domain.Storer
	KeepDays int // goes with StoredBy
}

var artifactKinds = map[string][]string{
	"figure": {".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".pdf"},
	"table":  {".csv", ".tsv", ".xlsx", ".parquet"},
	"log":    {".log", ".out", ".err"},
	"config": {".yaml", ".yml", ".toml", ".ini", ".cfg"},
	"text":   {".md", ".txt", ".rst", ".html"},
	"data":   {".json", ".jsonl", ".npy", ".npz", ".pkl"},
	"code":   {".py", ".sh", ".ipynb", ".r", ".jl", ".go", ".js", ".ts"},
}

func guessKind(name string) string {
	ext := strings.ToLower(path.Ext(name))
	for kind, exts := range artifactKinds {
		for _, e := range exts {
			if e == ext {
				return kind
			}
		}
	}
	return "other"
}

func validKind(v any) bool {
	s, _ := v.(string)
	_, ok := artifactKinds[s]
	return ok || s == "other"
}

// Freeze makes a artifact of what is at the path as it is now. The second
// result is false when the same content was already frozen and that artifact
// is returned instead.
// Freeze makes the artifact, or finds the one already made of the same
// content, and records what it belongs to when that is given.
func (b *Artifacts) Freeze(ctx context.Context, p domain.Principal, in NewArtifact) (domain.Artifact, bool, error) {
	belongs, err := domain.ParseContext(in.Context)
	if err != nil {
		return domain.Artifact{}, false, err
	}
	a, created, err := b.freeze(ctx, p, in)
	if err != nil || in.Context == nil {
		return a, created, err
	}
	a.Context = belongs
	return a, created, b.Artifacts.SetContext(ctx, a.ID, belongs)
}

// Describe corrects what an artifact belongs to. Its content stays as it
// is. The owner may do it, and a connection that may freeze, for an
// artifact of its space.
func (b *Artifacts) Describe(ctx context.Context, p domain.Principal, id string, c []domain.Belonging) (domain.Artifact, error) {
	if !domain.CanPublish(p) {
		if p.Kind == domain.PrincipalAnonymous {
			return domain.Artifact{}, domain.ErrUnauthenticated
		}
		return domain.Artifact{}, domain.ErrForbidden
	}
	belongs, err := domain.ParseContext(c)
	if err != nil {
		return domain.Artifact{}, err
	}
	a, err := b.Artifacts.Get(ctx, id)
	if err != nil {
		return domain.Artifact{}, err
	}
	if a.DeletedAt != nil {
		return domain.Artifact{}, domain.ErrGone
	}
	if p.Scope != "" {
		chain, err := b.Library.Nodes.Chain(ctx, a.Node)
		if err != nil || !domain.CanRead(p, chain) {
			return domain.Artifact{}, domain.ErrNotFound
		}
	}
	a.Context = belongs
	return a, b.Artifacts.SetContext(ctx, id, belongs)
}

// ErrOutsideSpace is what freezing answers outside every space.
var ErrOutsideSpace = fmt.Errorf("%w: an artifact is made inside the space of a connected service; choose a file or folder in one", domain.ErrInvalid)

// inSpace checks that the node lies inside a connection's space, below its
// top folder. An artifact always belongs to a connection: that is what says
// whose it is, who may delete it and which limit it counts against.
func (b *Artifacts) inSpace(ctx context.Context, id domain.NodeID) error {
	chain, err := b.Library.Nodes.Chain(ctx, id)
	if err != nil {
		return err
	}
	conns, err := b.Connections.List(ctx)
	if err != nil {
		return err
	}
	for _, n := range chain[1:] {
		for _, c := range conns {
			if n.ID == c.Root {
				return nil
			}
		}
	}
	return ErrOutsideSpace
}

func (b *Artifacts) freeze(ctx context.Context, p domain.Principal, in NewArtifact) (domain.Artifact, bool, error) {
	if !domain.CanPublish(p) {
		if p.Kind == domain.PrincipalAnonymous {
			return domain.Artifact{}, false, domain.ErrUnauthenticated
		}
		return domain.Artifact{}, false, fmt.Errorf("%w: this token may not publish", domain.ErrForbidden)
	}
	if len(in.Path) == 0 {
		return domain.Artifact{}, false, fmt.Errorf("%w: name a file or folder to publish, not the whole library", domain.ErrInvalid)
	}
	id, err := b.Library.Resolve(ctx, p, domain.RootID, in.Path)
	if err != nil {
		return domain.Artifact{}, false, err
	}
	if err := b.inSpace(ctx, id); err != nil {
		return domain.Artifact{}, false, err
	}
	entries, err := b.Library.Archive(ctx, p, []domain.NodeID{id})
	if err != nil {
		return domain.Artifact{}, false, err
	}

	var (
		files []domain.ArtifactFile
		given = map[string]any{}
		lines []string
		total int64
	)
	for _, e := range entries {
		if e.Node.IsFolder() {
			continue
		}
		// Archive paths start with the top name: "run-1/figs/a.png".
		rel := e.Path
		if _, rest, ok := strings.Cut(e.Path, "/"); ok {
			rel = rest
		}
		lines = append(lines, e.Node.SHA256+"  "+rel+"\n")
		if rel == ManifestName {
			if given, err = readManifest(ctx, e); err != nil {
				return domain.Artifact{}, false, err
			}
			continue
		}
		files = append(files, domain.ArtifactFile{
			Path: rel, BlobKey: e.Node.BlobKey, Size: e.Node.Size,
			SHA256: e.Node.SHA256, ContentType: e.Node.ContentType,
		})
		total += e.Node.Size
	}
	if len(files) == 0 {
		return domain.Artifact{}, false, fmt.Errorf("%w: there are no files to publish at this path", domain.ErrInvalid)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	sort.Strings(lines)

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title, _ = given["title"].(string)
	}
	if title == "" {
		title = in.Path[len(in.Path)-1]
	}
	sum := sha256.New()
	io.WriteString(sum, title+"\n"+strings.Join(lines, ""))
	digest := hex.EncodeToString(sum.Sum(nil))
	if same, err := b.Artifacts.ByDigest(ctx, digest); err == nil {
		return same, false, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Artifact{}, false, err
	}

	now := b.Clock.Now()
	artifact := domain.Artifact{
		ID: b.Secrets.NewToken(), Title: title, Path: strings.Join(in.Path, "/"), Digest: digest, Node: id,
		Files: len(files), Bytes: total, CreatedAt: now, StoredBy: p.Storer(),
	}
	keep := p.KeepDays
	if in.StoredBy != nil {
		artifact.StoredBy, keep = *in.StoredBy, in.KeepDays
	}
	if keep > 0 {
		until := now.AddDate(0, 0, keep)
		artifact.KeptUntil = &until
	}
	if artifact.Manifest, err = buildManifest(given, artifact, in.Path, files); err != nil {
		return domain.Artifact{}, false, err
	}
	if err := b.Artifacts.Insert(ctx, artifact, files); err != nil {
		if errors.Is(err, domain.ErrConflict) { // frozen by someone else just now
			if same, err := b.Artifacts.ByDigest(ctx, digest); err == nil {
				return same, false, nil
			}
		}
		return domain.Artifact{}, false, err
	}
	if err := b.Library.sealInSpace(ctx, id); err != nil {
		return domain.Artifact{}, false, err
	}
	return artifact, true, nil
}

func readManifest(ctx context.Context, e ArchiveEntry) (map[string]any, error) {
	bad := func(why string) error {
		return fmt.Errorf("%w: %s %s", domain.ErrInvalid, ManifestName, why)
	}
	if e.Node.Size > maxManifest {
		return nil, bad("is too large")
	}
	rc, err := e.Open(ctx, 0, -1)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	var m map[string]any
	if err := json.NewDecoder(rc).Decode(&m); err != nil || m == nil {
		return nil, bad("must be a JSON object")
	}
	return m, nil
}

// buildManifest completes what the uploader wrote. Fields it does not know
// are kept as they are; facts about the files come from the files.
func buildManifest(given map[string]any, b domain.Artifact, from []string, files []domain.ArtifactFile) ([]byte, error) {
	m := given
	described := map[string]map[string]any{}
	if list, ok := m["files"]; ok {
		items, ok := list.([]any)
		if !ok {
			return nil, fmt.Errorf("%w: %s: \"files\" must be a list", domain.ErrInvalid, ManifestName)
		}
		for _, it := range items {
			entry, _ := it.(map[string]any)
			name, _ := entry["path"].(string)
			if name == "" {
				return nil, fmt.Errorf("%w: %s: every entry of \"files\" needs a \"path\"", domain.ErrInvalid, ManifestName)
			}
			described[name] = entry
		}
	}
	out := make([]any, 0, len(files))
	for _, f := range files {
		entry := described[f.Path]
		if entry == nil {
			entry = map[string]any{}
		}
		delete(described, f.Path)
		if !validKind(entry["kind"]) {
			entry["kind"] = guessKind(f.Path)
		}
		for _, k := range []string{"title", "description"} {
			if _, ok := entry[k].(string); !ok {
				entry[k] = ""
			}
		}
		entry["path"], entry["mediaType"], entry["size"], entry["sha256"] = f.Path, f.ContentType, f.Size, f.SHA256
		out = append(out, entry)
	}
	for name := range described {
		// A description of a file that is not there would mislead readers.
		return nil, fmt.Errorf("%w: %s describes %q, which was not uploaded", domain.ErrInvalid, ManifestName, name)
	}

	// The place it was frozen from names the run, unless the uploader said.
	tail := func(i int) string {
		if len(from) >= i {
			return from[len(from)-i]
		}
		return ""
	}
	for k, v := range map[string]string{"run": tail(1), "experiment": tail(2), "project": tail(3), "description": ""} {
		if _, ok := m[k].(string); !ok {
			m[k] = v
		}
	}
	m["schema"], m["id"], m["title"] = ManifestSchema, b.ID, b.Title
	m["createdAt"] = b.CreatedAt.UTC().Format(time.RFC3339)
	m["files"] = out
	if _, ok := m["external"].([]any); !ok {
		m["external"] = []any{}
	}
	return json.MarshalIndent(m, "", "  ")
}

// Get returns a artifact to anyone who has its id. A deleted artifact is
// domain.ErrGone, so a reader can tell "removed" from "wrong address".
func (b *Artifacts) Get(ctx context.Context, id string) (domain.Artifact, error) {
	artifact, err := b.Artifacts.Get(ctx, id)
	if err != nil {
		return domain.Artifact{}, err
	}
	if artifact.DeletedAt != nil {
		return domain.Artifact{}, domain.ErrGone
	}
	return artifact, nil
}

// Open returns one file of a artifact.
func (b *Artifacts) Open(ctx context.Context, id, name string) (domain.Artifact, domain.ArtifactFile, OpenFunc, error) {
	artifact, err := b.Get(ctx, id)
	if err != nil {
		return domain.Artifact{}, domain.ArtifactFile{}, nil, err
	}
	f, err := b.Artifacts.File(ctx, id, name)
	if err != nil {
		return domain.Artifact{}, domain.ArtifactFile{}, nil, err
	}
	return artifact, f, func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
		return b.Blobs.Get(ctx, f.BlobKey, offset, length)
	}, nil
}

func (b *Artifacts) List(ctx context.Context, p domain.Principal) ([]domain.Artifact, error) {
	if !p.IsAdmin() {
		return nil, domain.ErrUnauthenticated
	}
	all, err := b.Artifacts.List(ctx)
	if err != nil || p.Scope == "" {
		return all, err
	}
	out := []domain.Artifact{}
	for _, artifact := range all {
		if chain, err := b.Library.Nodes.Chain(ctx, artifact.Node); err == nil && domain.CanRead(p, chain) {
			out = append(out, artifact)
		}
	}
	return out, nil
}

// Delete removes a artifact for good. Its address answers "gone" from then on.
//
// The owner deletes any artifact. A connection deletes its own with a write
// token: an artifact frozen from a folder in its space. withFiles also moves
// that folder to the trash, so nothing of it is left in the space.
// Expire deletes, with their files, the artifacts whose keeping has run
// out by the given time. The time each goes was fixed when it was made.
func (b *Artifacts) Expire(ctx context.Context, now time.Time) (int, error) {
	old, err := b.Artifacts.Outstayed(ctx, now)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range old {
		if err := b.Delete(ctx, system, a.ID, true); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (b *Artifacts) Delete(ctx context.Context, p domain.Principal, id string, withFiles bool) (err error) {
	if err := RequireMayWrite(p); err != nil {
		return err
	}
	artifact, err := b.Artifacts.Get(ctx, id)
	if err != nil {
		return err
	}
	if p.Scope != "" {
		// To a connection, an artifact of another space does not exist.
		chain, err := b.Library.Nodes.Chain(ctx, artifact.Node)
		if err != nil || !domain.CanWriteIn(p, chain) {
			return domain.ErrNotFound
		}
	}
	if withFiles && artifact.Node != "" {
		defer func() {
			if terr := b.Library.Trash(context.WithoutCancel(ctx), p, []domain.NodeID{artifact.Node}); terr != nil && !errors.Is(terr, domain.ErrNotFound) && err == nil {
				err = terr
			}
		}()
	}
	if artifact.DeletedAt != nil {
		return nil
	}
	keys, err := b.Artifacts.Delete(ctx, id, b.Clock.Now())
	if err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx)
	for _, k := range keys {
		if used, err := b.Refs.InUse(ctx, k); err == nil && !used {
			_ = b.Blobs.Delete(ctx, k)
		}
	}
	return nil
}
