package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

type Artifacts struct{ db *sql.DB }

const artifactCols = "id, title, path, digest, manifest, files, bytes, created_at, deleted_at, node, context, stored_by, stored_by_name, kept_until"

func scanArtifact(row scanner) (domain.Artifact, error) {
	var (
		b        domain.Artifact
		manifest string
		belongs  string
		created  int64
		deleted  sql.NullInt64
		kept     sql.NullInt64
	)
	err := row.Scan(&b.ID, &b.Title, &b.Path, &b.Digest, &manifest, &b.Files, &b.Bytes, &created, &deleted, &b.Node, &belongs, &b.StoredBy.TokenID, &b.StoredBy.Name, &kept)
	if err != nil {
		return domain.Artifact{}, mapErr(err)
	}
	_ = json.Unmarshal([]byte(belongs), &b.Context)
	b.KeptUntil = fromMsPtr(kept)
	b.Manifest, b.CreatedAt, b.DeletedAt = []byte(manifest), fromMs(created), fromMsPtr(deleted)
	return b, nil
}

func (r *Artifacts) Insert(ctx context.Context, b domain.Artifact, files []domain.ArtifactFile) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO artifacts (`+artifactCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.Title, b.Path, b.Digest, string(b.Manifest), b.Files, b.Bytes, ms(b.CreatedAt), msPtr(b.DeletedAt), b.Node, contextJSON(b.Context), b.StoredBy.TokenID, b.StoredBy.Name, msPtr(b.KeptUntil))
	if err != nil {
		return mapErr(err)
	}
	for _, f := range files {
		_, err = tx.ExecContext(ctx, `INSERT INTO artifact_files (artifact_id, path, blob_key, size, sha256, content_type)
			VALUES (?, ?, ?, ?, ?, ?)`, b.ID, f.Path, f.BlobKey, f.Size, f.SHA256, f.ContentType)
		if err != nil {
			return mapErr(err)
		}
	}
	return tx.Commit()
}

func (r *Artifacts) Get(ctx context.Context, id string) (domain.Artifact, error) {
	return scanArtifact(r.db.QueryRowContext(ctx, `SELECT `+artifactCols+` FROM artifacts WHERE id = ?`, id))
}

func contextJSON(c []domain.Belonging) string {
	if len(c) == 0 {
		return "[]"
	}
	raw, _ := json.Marshal(c)
	return string(raw)
}

// Outstayed lists the live artifacts whose keeping ran out before the time.
func (r *Artifacts) Outstayed(ctx context.Context, before time.Time) ([]domain.Artifact, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+artifactCols+` FROM artifacts
		WHERE deleted_at IS NULL AND kept_until IS NOT NULL AND kept_until <= ? ORDER BY kept_until LIMIT 200`, ms(before))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Artifact
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *Artifacts) SetContext(ctx context.Context, id string, c []domain.Belonging) error {
	return affected(r.db.ExecContext(ctx, `UPDATE artifacts SET context = ? WHERE id = ?`, contextJSON(c), id))
}

func (r *Artifacts) ByDigest(ctx context.Context, digest string) (domain.Artifact, error) {
	return scanArtifact(r.db.QueryRowContext(ctx,
		`SELECT `+artifactCols+` FROM artifacts WHERE digest = ? AND deleted_at IS NULL`, digest))
}

func (r *Artifacts) File(ctx context.Context, id, path string) (domain.ArtifactFile, error) {
	var f domain.ArtifactFile
	err := r.db.QueryRowContext(ctx, `SELECT path, blob_key, size, sha256, content_type
		FROM artifact_files WHERE artifact_id = ? AND path = ?`, id, path).
		Scan(&f.Path, &f.BlobKey, &f.Size, &f.SHA256, &f.ContentType)
	return f, mapErr(err)
}

func (r *Artifacts) ByNodes(ctx context.Context, nodes []domain.NodeID) ([]domain.Artifact, error) {
	if len(nodes) == 0 {
		return nil, nil
	}
	args := make([]any, len(nodes))
	for i, n := range nodes {
		args[i] = n
	}
	rows, err := r.db.QueryContext(ctx, `SELECT `+artifactCols+` FROM artifacts
		WHERE deleted_at IS NULL AND node IN (?`+strings.Repeat(", ?", len(nodes)-1)+`)
		ORDER BY created_at`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Artifact
	for rows.Next() {
		b, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Artifacts) List(ctx context.Context) ([]domain.Artifact, error) {
	rows, err := r.db.QueryContext(ctx,
		`SELECT `+artifactCols+` FROM artifacts WHERE deleted_at IS NULL ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Artifact{}
	for rows.Next() {
		b, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *Artifacts) Delete(ctx context.Context, id string, at time.Time) ([]string, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT blob_key FROM artifact_files WHERE artifact_id = ?`, id)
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
	if _, err := tx.ExecContext(ctx, `DELETE FROM artifact_files WHERE artifact_id = ?`, id); err != nil {
		return nil, err
	}
	// The row stays, so the address can say "gone" instead of "never existed".
	if err := affected(tx.ExecContext(ctx,
		`UPDATE artifacts SET deleted_at = ?, manifest = '{}' WHERE id = ? AND deleted_at IS NULL`, ms(at), id)); err != nil {
		return nil, err
	}
	return keys, tx.Commit()
}

// InUse reports whether a file or a artifact still points at the blob.
func (r *Artifacts) InUse(ctx context.Context, key string) (bool, error) {
	var used bool
	err := r.db.QueryRowContext(ctx, `SELECT
		EXISTS(SELECT 1 FROM nodes WHERE blob_key = ?) OR
		EXISTS(SELECT 1 FROM artifact_files WHERE blob_key = ?)`, key, key).Scan(&used)
	return used, err
}
