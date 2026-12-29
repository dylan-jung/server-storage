package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

type Tickets struct{ db *sql.DB }

const ticketCols = "id, ticket_hash, folder, path, files, created_at, expires_at, finished_at, issued_by, issued_by_name, keep_days"

func scanTicket(row scanner) (domain.UploadTicket, error) {
	var (
		t                domain.UploadTicket
		created, expires int64
		finished         sql.NullInt64
	)
	err := row.Scan(&t.ID, &t.TicketHash, &t.Folder, &t.Path, &t.Files, &created, &expires, &finished, &t.IssuedBy.TokenID, &t.IssuedBy.Name, &t.KeepDays)
	t.CreatedAt, t.ExpiresAt, t.FinishedAt = fromMs(created), fromMs(expires), fromMsPtr(finished)
	return t, mapErr(err)
}

func (r *Tickets) Insert(ctx context.Context, t domain.UploadTicket) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO upload_tickets (`+ticketCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.TicketHash, t.Folder, t.Path, t.Files, ms(t.CreatedAt), ms(t.ExpiresAt), msPtr(t.FinishedAt), t.IssuedBy.TokenID, t.IssuedBy.Name, t.KeepDays)
	return mapErr(err)
}

func (r *Tickets) ByHash(ctx context.Context, hash string) (domain.UploadTicket, error) {
	return scanTicket(r.db.QueryRowContext(ctx, `SELECT `+ticketCols+` FROM upload_tickets WHERE ticket_hash = ?`, hash))
}

func (r *Tickets) AddFile(ctx context.Context, id string, limit int) error {
	res, err := r.db.ExecContext(ctx, `UPDATE upload_tickets SET files = files + 1 WHERE id = ? AND files < ?`, id, limit)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: one upload holds at most %d files", domain.ErrTooLarge, limit)
	}
	return nil
}

func (r *Tickets) Finish(ctx context.Context, id string, at time.Time) error {
	return affected(r.db.ExecContext(ctx, `UPDATE upload_tickets SET finished_at = ? WHERE id = ? AND finished_at IS NULL`, ms(at), id))
}

func (r *Tickets) Abandoned(ctx context.Context, before time.Time) ([]domain.UploadTicket, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+ticketCols+` FROM upload_tickets
		WHERE finished_at IS NULL AND expires_at < ?`, ms(before))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.UploadTicket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *Tickets) Delete(ctx context.Context, id string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM upload_tickets WHERE id = ?`, id)
	return err
}
