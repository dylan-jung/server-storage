package sqlite

import (
	"context"
	"database/sql"

	"github.com/dylan-jung/cabinet/internal/domain"
)

type Connections struct{ db *sql.DB }

func (r *Connections) Insert(ctx context.Context, s domain.Connection) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO connections (id, name, root, quota, created_at) VALUES (?, ?, ?, ?, ?)`,
		s.ID, s.Name, s.Root, s.QuotaBytes, ms(s.CreatedAt))
	return mapErr(err)
}

func (r *Connections) List(ctx context.Context) ([]domain.Connection, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, name, root, quota, created_at FROM connections ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Connection{}
	for rows.Next() {
		var (
			s       domain.Connection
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

func (r *Connections) SetQuota(ctx context.Context, id string, bytes int64) error {
	return affected(r.db.ExecContext(ctx, `UPDATE connections SET quota = ? WHERE id = ?`, bytes, id))
}
