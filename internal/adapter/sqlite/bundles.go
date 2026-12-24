package sqlite

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/dylan-jung/server-storage/internal/domain"
)

type Bundles struct{ db *sql.DB }

const bundleCols = "id, title, path, digest, manifest, files, bytes, created_at, deleted_at, node"

func scanBundle(row scanner) (domain.Bundle, error) {
	var (
		b        domain.Bundle
		manifest string
		created  int64
		deleted  sql.NullInt64
	)
	err := row.Scan(&b.ID, &b.Title, &b.Path, &b.Digest, &manifest, &b.Files, &b.Bytes, &created, &deleted, &b.Node)
	if err != nil {
		return domain.Bundle{}, mapErr(err)
	}
	b.Manifest, b.CreatedAt, b.DeletedAt = []byte(manifest), fromMs(created), fromMsPtr(deleted)
	return b, nil
}

func (r *Bundles) Insert(ctx context.Context, b domain.Bundle, files []domain.BundleFile) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO bundles (`+bundleCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Title, b.Path, b.Digest, string(b.Manifest), b.Files, b.Bytes, ms(b.CreatedAt), msPtr(b.DeletedAt), b.Node)
	if err != nil {
		return mapErr(err)
	}
	for _, f := range files {
		_, err = tx.ExecContext(ctx, `INSERT INTO bundle_files (bundle_id, path, blob_key, size, sha256, content_type)
			VALUES (?, ?, ?, ?, ?, ?)`, b.ID, f.Path, f.BlobKey, f.Size, f.SHA256, f.ContentType)
		if err != nil {
			return mapErr(err)
		}
	}
	return tx.Commit()
}

func (r *Bundles) Get(ctx context.Context, id string) (domain.Bundle, error) {
	return scanBundle(r.db.QueryRowContext(ctx, `SELECT `+bundleCols+` FROM bundles WHERE id = ?`, id))
}

func (r *Bundles) ByDigest(ctx context.Context, digest string) (domain.Bundle, error) {
	return scanBundle(r.db.QueryRowContext(ctx,
		`SELECT `+bundleCols+` FROM bundles WHERE digest = ? AND deleted_at IS NULL`, digest))
}

func (r *Bundles) File(ctx context.Context, id, path string) (domain.BundleFile, error) {
	var f domain.BundleFile
	err := r.db.QueryRowContext(ctx, `SELECT path, blob_key, size, sha256, content_type
		FROM bundle_files WHERE bundle_id = ? AND path = ?`, id, path).
		Scan(&f.Path, &f.BlobKey, &f.Size, &f.SHA256, &f.ContentType)
	return f, mapErr(err)
}

func (r *Bundles) ByNodes(ctx context.Context, nodes []domain.NodeID) ([]domain.Bundle, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	args := make([]any, len(nodes))
	for i, n := range nodes {
		args[i] = n
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+bundleCols+` FROM bundles
		WHERE deleted_at IS NULL AND node IN (?`+strings.Repeat(", ?", len(nodes)-1)+`)
		ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Bundle
	for rows.Next() {
		b, err := scanBundle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Bundles) List(ctx context.Context) ([]domain.Bundle, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+bundleCols+` FROM bundles WHERE deleted_at IS NULL ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Bundle{}
	for rows.Next() {
		b, err := scanBundle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Bundles) Delete(ctx context.Context, id string, at time.Time) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT blob_key FROM bundle_files WHERE bundle_id = ?`, id)
	if err != nil {
		return nil, err
	}
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return nil, err
		}
		keys = append(keys, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bundle_files WHERE bundle_id = ?`, id); err != nil {
		return nil, err
	}
	// The row stays, so the address can say "gone" instead of "never existed".
	if err := affected(tx.ExecContext(ctx,
		`UPDATE bundles SET deleted_at = ?, manifest = '{}' WHERE id = ? AND deleted_at IS NULL`, ms(at), id)); err != nil {
		return nil, err
	}
	return keys, tx.Commit()
}

// InUse reports whether a file or a bundle still points at the blob.
func (r *Bundles) InUse(ctx context.Context, key string) (bool, error) {
	var used bool
	err := r.db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM nodes WHERE blob_key = ?) OR
		EXISTS(SELECT 1 FROM bundle_files WHERE blob_key = ?)`, key, key).Scan(&used)
	return used, err
}
