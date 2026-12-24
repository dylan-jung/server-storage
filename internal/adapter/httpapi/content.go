package httpapi

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"github.com/dylan-jung/server-storage/internal/domain"
	"github.com/dylan-jung/server-storage/internal/usecase"
)

// activeTypes are formats a browser would run as a page of this site.
var activeTypes = []string{"text/html", "application/xhtml+xml", "image/svg+xml", "text/xml", "application/xml"}

func disposition(kind, name string) string {
	return fmt.Sprintf("%s; filename*=UTF-8''%s", kind, url.PathEscape(name))
}

// content serves a file with Range support.
func (s *Server) content(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	s.serveNode(w, r, p, nodeID(r))
}

// shareRaw serves a file addressed by its path below the share's root.
func (s *Server) shareRaw(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	var names []string
	for _, part := range strings.Split(r.PathValue("path"), "/") {
		if part != "" {
			names = append(names, part)
		}
	}
	id, err := s.Library.Resolve(r.Context(), p, p.ShareRoot, names)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.serveNode(w, r, p, id)
}

func (s *Server) serveNode(w http.ResponseWriter, r *http.Request, p domain.Principal, id domain.NodeID) {
	node, open, err := s.Library.Open(r.Context(), p, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	h := w.Header()
	// Uploaded files are untrusted. Never let the browser guess a type, and
	// run anything page-like in a sandbox: its scripts get an opaque origin
	// and cannot act as this site (or its logged-in admin).
	h.Set("X-Content-Type-Options", "nosniff")
	base, _, _ := mime.ParseMediaType(node.ContentType)
	for _, t := range activeTypes {
		if base == t {
			h.Set("Content-Security-Policy", "sandbox allow-scripts allow-forms allow-popups allow-modals")
		}
	}
	kind := "inline"
	if r.URL.Query().Has("download") {
		kind = "attachment"
	}
	h.Set("Content-Disposition", disposition(kind, node.Name.String()))
	h.Set("Content-Type", node.ContentType)
	h.Set("ETag", `"`+node.SHA256+`"`)
	// Who may read can change at any time, so caches must always ask again.
	h.Set("Cache-Control", "private, no-cache")

	body := &blobSeeker{ctx: r.Context(), open: open, size: node.Size}
	defer body.Close()
	http.ServeContent(w, r, "", node.UpdatedAt, body)
}

// blobSeeker lets http.ServeContent (which wants to seek) read from a store
// that only offers "open at offset". The blob is opened lazily at whatever
// position the first Read happens.
type blobSeeker struct {
	ctx   context.Context
	open  usecase.OpenFunc
	size  int64
	pos   int64
	rc    io.ReadCloser
	rcPos int64
}

func (b *blobSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekCurrent:
		offset += b.pos
	case io.SeekEnd:
		offset += b.size
	}
	if offset < 0 {
		return 0, errors.New("negative position")
	}
	b.pos = offset
	return offset, nil
}

func (b *blobSeeker) Read(p []byte) (int, error) {
	if b.pos >= b.size {
		return 0, io.EOF
	}
	if b.rc == nil || b.rcPos != b.pos {
		b.Close()
		rc, err := b.open(b.ctx, b.pos, -1)
		if err != nil {
			return 0, err
		}
		b.rc, b.rcPos = rc, b.pos
	}
	n, err := b.rc.Read(p)
	b.pos += int64(n)
	b.rcPos = b.pos
	return n, err
}

func (b *blobSeeker) Close() error {
	if b.rc == nil {
		return nil
	}
	err := b.rc.Close()
	b.rc = nil
	return err
}

// archive streams the selected nodes as one zip, written straight to the
// response: nothing is buffered on disk or in memory, whatever the size.
//
//	GET /api/archive?ids=a,b,c
func (s *Server) archive(w http.ResponseWriter, r *http.Request, p domain.Principal) {
	ids := splitIDs(r.URL.Query().Get("ids"))
	if len(ids) == 0 {
		writeError(w, http.StatusBadRequest, "invalid", "no ids given")
		return
	}
	s.archiveNodes(w, r, p, ids)
}

func (s *Server) archiveNodes(w http.ResponseWriter, r *http.Request, p domain.Principal, ids []domain.NodeID) {
	entries, err := s.Library.Archive(r.Context(), p, ids)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := "files"
	if len(ids) == 1 && len(entries) > 0 {
		name = strings.TrimSuffix(entries[0].Path, "/")
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", disposition("attachment", name+".zip"))
	w.Header().Set("Cache-Control", "no-store")

	if err := writeZip(r.Context(), w, entries); err != nil {
		// The status line is long gone. Cut the connection so the browser
		// reports a failed download instead of keeping a broken archive.
		if r.Context().Err() == nil {
			s.Log.Error("archive failed", "err", err)
		}
		panic(http.ErrAbortHandler)
	}
}

// writeZip stores entries uncompressed: most large files (video, images,
// PDFs) do not shrink, and it keeps CPU use flat. archive/zip switches to
// zip64 and flags UTF-8 names by itself.
func writeZip(ctx context.Context, w io.Writer, entries []usecase.ArchiveEntry) error {
	zw := zip.NewWriter(w)
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		fw, err := zw.CreateHeader(&zip.FileHeader{
			Name:     e.Path,
			Method:   zip.Store,
			Modified: e.Node.UpdatedAt,
		})
		if err != nil {
			return err
		}
		if e.Open == nil {
			continue // a folder
		}
		rc, err := e.Open(ctx, 0, -1)
		if err != nil {
			return fmt.Errorf("%s: %w", e.Path, err)
		}
		_, err = io.Copy(fw, rc)
		rc.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", e.Path, err)
		}
	}
	return zw.Close()
}
