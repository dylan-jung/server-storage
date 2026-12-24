package sqlite

import (
	"context"
	"database/sql"

	"github.com/dylan-jung/server-storage/internal/domain"
)

type Spaces struct{ db *sql.DB }

func (r *Spaces) Insert(ctx context.Context, s domain.Space) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO spaces (id, name, root, quota, created_at) VALUES (?, ?, ?, ?, ?)`,
		s.ID, s.Name, s.Root, s.QuotaBytes, ms(s.CreatedAt))
	return mapErr(err)
}

func (r *Spaces) List(ctx context.Context) ([]domain.Space, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, root, quota, created_at FROM spaces ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Space{}
	for rows.Next() {
		var (
			s       domain.Space
			created int64
		)
		if err := rows.Scan(&s.ID, &s.Name, &s.Root, &s.QuotaBytes, &created); err != nil {
			return nil, err
		}
		s.CreatedAt = fromMs(created)
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Spaces) SetQuota(ctx context.Context, id string, bytes int64) error {
	return affected(r.db.ExecContext(ctx, `UPDATE spaces SET quota = ? WHERE id = ?`, bytes, id))
}
