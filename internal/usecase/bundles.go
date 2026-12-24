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

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase/port"
)

const (
	// ManifestName is the file in a folder that describes its contents, and
	// the name the finished manifest is served under.
	ManifestName   = "manifest.json"
	ManifestSchema = "labbook-artifact/1"
	maxManifest    = 1 << 20
)

// Bundles freezes files and folders into copies that never change.
type Bundles struct {
	Library *Library
	Bundles port.BundleRepository
	Refs    port.BlobRefs
	Blobs   port.BlobStore
	Secrets port.Secrets
	Clock   port.Clock
}

type NewBundle struct {
	Path  []string // from the root of the library
	Title string
}

var bundleKinds = map[string][]string{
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
	for kind, exts := range bundleKinds {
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
	_, ok := bundleKinds[s]
	return ok || s == "other"
}

// Freeze makes a bundle of what is at the path as it is now. The second
// result is false when the same content was already frozen and that bundle
// is returned instead.
func (b *Bundles) Freeze(ctx context.Context, p domain.Principal, in NewBundle) (domain.Bundle, bool, error) {
	if !domain.CanPublish(p) {
		if p.Kind == domain.PrincipalAnonymous {
			return domain.Bundle{}, false, domain.ErrUnauthenticated
		}
		return domain.Bundle{}, false, fmt.Errorf("%w: this token may not publish", domain.ErrForbidden)
	}
	if len(in.Path) == 0 {
		return domain.Bundle{}, false, fmt.Errorf("%w: name a file or folder to publish, not the whole library", domain.ErrInvalid)
	}
	id, err := b.Library.Resolve(ctx, p, domain.RootID, in.Path)
	if err != nil {
		return domain.Bundle{}, false, err
	}
	entries, err := b.Library.Archive(ctx, p, []domain.NodeID{id})
	if err != nil {
		return domain.Bundle{}, false, err
	}

	var (
		files []domain.BundleFile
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
				return domain.Bundle{}, false, err
			}
			continue
		}
		files = append(files, domain.BundleFile{
			Path: rel, BlobKey: e.Node.BlobKey, Size: e.Node.Size,
			SHA256: e.Node.SHA256, ContentType: e.Node.ContentType,
		})
		total += e.Node.Size
	}
	if len(files) == 0 {
		return domain.Bundle{}, false, fmt.Errorf("%w: there are no files to publish at this path", domain.ErrInvalid)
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
	if same, err := b.Bundles.ByDigest(ctx, digest); err == nil {
		return same, false, nil
	} else if !errors.Is(err, domain.ErrNotFound) {
		return domain.Bundle{}, false, err
	}

	now := b.Clock.Now()
	bundle := domain.Bundle{
		ID: b.Secrets.NewToken(), Title: title, Path: strings.Join(in.Path, "/"), Digest: digest, Node: id,
		Files: len(files), Bytes: total, CreatedAt: now,
	}
	if bundle.Manifest, err = buildManifest(given, bundle, in.Path, files); err != nil {
		return domain.Bundle{}, false, err
	}
	if err := b.Bundles.Insert(ctx, bundle, files); err != nil {
		if errors.Is(err, domain.ErrConflict) { // frozen by someone else just now
			if same, err := b.Bundles.ByDigest(ctx, digest); err == nil {
				return same, false, nil
			}
		}
		return domain.Bundle{}, false, err
	}
	if err := b.Library.sealInSpace(ctx, id); err != nil {
		return domain.Bundle{}, false, err
	}
	return bundle, true, nil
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
func buildManifest(given map[string]any, b domain.Bundle, from []string, files []domain.BundleFile) ([]byte, error) {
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

// Get returns a bundle to anyone who has its id. A deleted bundle is
// domain.ErrGone, so a reader can tell "removed" from "wrong address".
func (b *Bundles) Get(ctx context.Context, id string) (domain.Bundle, error) {
	bundle, err := b.Bundles.Get(ctx, id)
	if err != nil {
		return domain.Bundle{}, err
	}
	if bundle.DeletedAt != nil {
		return domain.Bundle{}, domain.ErrGone
	}
	return bundle, nil
}

// Open returns one file of a bundle.
func (b *Bundles) Open(ctx context.Context, id, name string) (domain.Bundle, domain.BundleFile, OpenFunc, error) {
	bundle, err := b.Get(ctx, id)
	if err != nil {
		return domain.Bundle{}, domain.BundleFile{}, nil, err
	}
	f, err := b.Bundles.File(ctx, id, name)
	if err != nil {
		return domain.Bundle{}, domain.BundleFile{}, nil, err
	}
	return bundle, f, func(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
		return b.Blobs.Get(ctx, f.BlobKey, offset, length)
	}, nil
}

func (b *Bundles) List(ctx context.Context, p domain.Principal) ([]domain.Bundle, error) {
	if !p.IsAdmin() {
		return nil, domain.ErrUnauthenticated
	}
	all, err := b.Bundles.List(ctx)
	if err != nil || p.Scope == "" {
		return all, err
	}
	out := []domain.Bundle{}
	for _, bundle := range all {
		if chain, err := b.Library.Nodes.Chain(ctx, bundle.Node); err == nil && domain.CanRead(p, chain) {
			out = append(out, bundle)
		}
	}
	return out, nil
}

// Delete removes a bundle for good. Its address answers "gone" from then on.
func (b *Bundles) Delete(ctx context.Context, p domain.Principal, id string) error {
	if err := requireWrite(p); err != nil {
		return err
	}
	bundle, err := b.Bundles.Get(ctx, id)
	if err != nil {
		return err
	}
	if bundle.DeletedAt != nil {
		return nil
	}
	keys, err := b.Bundles.Delete(ctx, id, b.Clock.Now())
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
