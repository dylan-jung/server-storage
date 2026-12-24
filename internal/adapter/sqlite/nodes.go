package sqlite

import (
	"context"
	"database/sql"
	"strings"

	"github.com/dylan-jung/server-storage/internal/domain"
)

type Nodes struct{ db *sql.DB }

// cols lists the node columns, optionally qualified with a table alias
// ("n."), in the order scanNode reads them.
func cols(alias string) string {
	names := []string{"id", "COALESCE(parent_id, '')", "name", "kind", "size", "content_type",
		"blob_key", "sha256", "created_at", "updated_at", "trashed_at", "sealed_at"}
	for i, n := range names {
		if n == "COALESCE(parent_id, '')" {
			names[i] = "COALESCE(" + alias + "parent_id, '')"
		} else {
			names[i] = alias + n
		}
	}
	return strings.Join(names, ", ")
}

var nodeCols = cols("")

type scanner interface{ Scan(dest ...any) error }

func scanNode(row scanner) (domain.Node, error) {
	var (
		n                domain.Node
		created, updated int64
		trashed, sealed  sql.NullInt64
	)
	err := row.Scan(&n.ID, &n.ParentID, &n.Name, &n.Kind, &n.Size, &n.ContentType,
		&n.BlobKey, &n.SHA256, &created, &updated, &trashed, &sealed)
	if err != nil {
		return domain.Node{}, mapErr(err)
	}
	n.CreatedAt, n.UpdatedAt, n.TrashedAt = fromMs(created), fromMs(updated), fromMsPtr(trashed)
	n.SealedAt = fromMsPtr(sealed)
	return n, nil
}

func (r *Nodes) query(ctx context.Context, q string, args ...any) ([]domain.Node, error) {
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (r *Nodes) Get(ctx context.Context, id domain.NodeID) (domain.Node, error) {
	return scanNode(r.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id = ?`, id))
}

func (r *Nodes) Chain(ctx context.Context, id domain.NodeID) ([]domain.Node, error) {
	chain, err := r.query(ctx, `
		WITH RECURSIVE up(id, depth) AS (
			SELECT id, 0 FROM nodes WHERE id = ?
			UNION ALL
			SELECT n.parent_id, up.depth + 1 FROM nodes n JOIN up ON n.id = up.id
			WHERE n.parent_id IS NOT NULL
		)
		SELECT `+cols("n.")+` FROM up JOIN nodes n ON n.id = up.id ORDER BY up.depth`, id)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return nil, domain.ErrNotFound
	}
	return chain, nil
}

func (r *Nodes) Children(ctx context.Context, parent domain.NodeID) ([]domain.Node, error) {
	return r.query(ctx, `SELECT `+nodeCols+` FROM nodes
		WHERE parent_id = ? AND trashed_at IS NULL
		ORDER BY kind = 'file', name COLLATE NOCASE`, parent)
}

func (r *Nodes) FindChild(ctx context.Context, parent domain.NodeID, name domain.Name) (domain.Node, error) {
	return scanNode(r.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes
		WHERE parent_id = ? AND name = ? AND trashed_at IS NULL`, parent, name))
}

func (r *Nodes) Insert(ctx context.Context, n domain.Node) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO nodes
		(id, parent_id, name, kind, size, content_type, blob_key, sha256, created_at, updated_at, trashed_at, sealed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.ParentID, n.Name, n.Kind, n.Size, n.ContentType, n.BlobKey, n.SHA256,
		ms(n.CreatedAt), ms(n.UpdatedAt), msPtr(n.TrashedAt), msPtr(n.SealedAt))
	return mapErr(err)
}

func (r *Nodes) Update(ctx context.Context, n domain.Node) error {
	var parent any = n.ParentID
	if n.IsRoot() {
		parent = nil
	}
	return affected(r.db.ExecContext(ctx, `UPDATE nodes SET
		parent_id = ?, name = ?, size = ?, content_type = ?, blob_key = ?, sha256 = ?,
		updated_at = ?, trashed_at = ?, sealed_at = ? WHERE id = ?`,
		parent, n.Name, n.Size, n.ContentType, n.BlobKey, n.SHA256,
		ms(n.UpdatedAt), msPtr(n.TrashedAt), msPtr(n.SealedAt), n.ID))
}

func (r *Nodes) Subtree(ctx context.Context, id domain.NodeID) ([]domain.Node, error) {
	return r.query(ctx, `
		WITH RECURSIVE down(id) AS (
			SELECT id FROM nodes WHERE id = ?
			UNION ALL
			SELECT n.id FROM nodes n JOIN down ON n.parent_id = down.id
		)
		SELECT `+cols("n.")+` FROM down JOIN nodes n ON n.id = down.id`, id)
}

func (r *Nodes) Delete(ctx context.Context, id domain.NodeID) error {
	if id == domain.RootID {
		return domain.ErrInvalid
	}
	// Children go with it through ON DELETE CASCADE.
	return affected(r.db.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id))
}

func (r *Nodes) Trashed(ctx context.Context) ([]domain.Node, error) {
	return r.query(ctx, `SELECT `+nodeCols+` FROM nodes
		WHERE trashed_at IS NOT NULL ORDER BY trashed_at DESC`)
}

func (r *Nodes) Search(ctx context.Context, query string, limit int) ([]domain.Node, error) {
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(query)
	return r.query(ctx, `SELECT `+nodeCols+` FROM nodes
		WHERE name LIKE ? ESCAPE '\' AND trashed_at IS NULL AND id != 'root'
		ORDER BY kind = 'file', name COLLATE NOCASE LIMIT ?`, "%"+esc+"%", limit)
}

func (r *Nodes) Usage(ctx context.Context) (int64, int64, error) {
	var files, bytes int64
	err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM nodes WHERE kind = 'file'`).Scan(&files, &bytes)
	if err != nil {
		return 0, 0, err
	}
	// Content only a bundle still holds takes space too; count each blob once.
	var held int64
	err = r.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM (
		SELECT MAX(size) AS size FROM bundle_files
		WHERE blob_key NOT IN (SELECT blob_key FROM nodes WHERE kind = 'file')
		GROUP BY blob_key)`).Scan(&held)
	bytes += held
	return files, bytes, err
}
