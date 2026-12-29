package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

type Users struct{ db *sql.DB }

func (r *Users) Count(ctx context.Context) (int, error) {
	var n int
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (r *Users) Insert(ctx context.Context, u domain.User) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO users (id, username, password_hash, subject, created_at) VALUES (?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.PasswordHash, u.Subject, ms(u.CreatedAt))
	return mapErr(err)
}

func (r *Users) ByUsername(ctx context.Context, username string) (domain.User, error) {
	var (
		u       domain.User
		created int64
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, subject, created_at FROM users WHERE username = ?`, username).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Subject, &created)
	u.CreatedAt = fromMs(created)
	return u, mapErr(err)
}

func (r *Users) SetPassword(ctx context.Context, id, passwordHash string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, id)
	return mapErr(err)
}

func (r *Users) Owner(ctx context.Context) (domain.User, error) {
	var (
		u       domain.User
		created int64
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT id, username, password_hash, subject, created_at FROM users ORDER BY created_at, id LIMIT 1`).
		Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Subject, &created)
	u.CreatedAt = fromMs(created)
	return u, mapErr(err)
}

func (r *Users) SetSubject(ctx context.Context, id, subject string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE users SET subject = ? WHERE id = ?`, subject, id)
	return mapErr(err)
}

type Sessions struct{ db *sql.DB }

func (r *Sessions) DeleteBySubject(ctx context.Context, subject string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE subject = ?`, subject)
	return mapErr(err)
}

func (r *Sessions) Insert(ctx context.Context, s domain.Session) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, kind, subject, expires_at) VALUES (?, ?, ?, ?)`,
		s.TokenHash, s.Kind, s.Subject, ms(s.ExpiresAt))
	return mapErr(err)
}

func (r *Sessions) Get(ctx context.Context, tokenHash string) (domain.Session, error) {
	var (
		s       domain.Session
		expires int64
	)
	err := r.db.QueryRowContext(ctx,
		`SELECT token_hash, kind, subject, expires_at FROM sessions WHERE token_hash = ?`, tokenHash).
		Scan(&s.TokenHash, &s.Kind, &s.Subject, &expires)
	s.ExpiresAt = fromMs(expires)
	return s, mapErr(err)
}

func (r *Sessions) Delete(ctx context.Context, tokenHash string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (r *Sessions) DeleteExpired(ctx context.Context, now time.Time) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, ms(now))
	return err
}

type Shares struct{ db *sql.DB }

const shareCols = `token, node_id, password_hash, expires_at, created_at, downloads`

func scanShare(row scanner) (domain.Share, error) {
	var (
		s       domain.Share
		expires sql.NullInt64
		created int64
	)
	err := row.Scan(&s.Token, &s.NodeID, &s.PasswordHash, &expires, &created, &s.Downloads)
	s.ExpiresAt, s.CreatedAt = fromMsPtr(expires), fromMs(created)
	return s, mapErr(err)
}

func (r *Shares) Insert(ctx context.Context, s domain.Share) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO shares (`+shareCols+`) VALUES (?, ?, ?, ?, ?, ?)`,
		s.Token, s.NodeID, s.PasswordHash, msPtr(s.ExpiresAt), ms(s.CreatedAt), s.Downloads)
	return mapErr(err)
}

func (r *Shares) Get(ctx context.Context, token string) (domain.Share, error) {
	return scanShare(r.db.QueryRowContext(ctx, `SELECT `+shareCols+` FROM shares WHERE token = ?`, token))
}

func (r *Shares) List(ctx context.Context) ([]domain.Share, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+shareCols+` FROM shares ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Share{}
	for rows.Next() {
		s, err := scanShare(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (r *Shares) Delete(ctx context.Context, token string) error {
	return affected(r.db.ExecContext(ctx, `DELETE FROM shares WHERE token = ?`, token))
}

func (r *Shares) CountDownload(ctx context.Context, token string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE shares SET downloads = downloads + 1 WHERE token = ?`, token)
	return err
}

type Tokens struct{ db *sql.DB }

const tokenCols = `id, name, token_hash, read_only, created_at, expires_at, last_used_at, publish, issue, issue_prefix, scope, keep_days`

func scanToken(row scanner) (domain.APIToken, error) {
	var (
		t             domain.APIToken
		created       int64
		expires, used sql.NullInt64
	)
	err := row.Scan(&t.ID, &t.Name, &t.TokenHash, &t.ReadOnly, &created, &expires, &used, &t.Publish, &t.Issue, &t.IssuePrefix, &t.Scope, &t.KeepDays)
	t.CreatedAt, t.ExpiresAt, t.LastUsedAt = fromMs(created), fromMsPtr(expires), fromMsPtr(used)
	return t, mapErr(err)
}

func (r *Tokens) Insert(ctx context.Context, t domain.APIToken) error {
	_, err := r.db.ExecContext(ctx, `INSERT INTO api_tokens (`+tokenCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Name, t.TokenHash, t.ReadOnly, ms(t.CreatedAt), msPtr(t.ExpiresAt), msPtr(t.LastUsedAt), t.Publish, t.Issue, t.IssuePrefix, t.Scope, t.KeepDays)
	return mapErr(err)
}

func (r *Tokens) ByHash(ctx context.Context, tokenHash string) (domain.APIToken, error) {
	return scanToken(r.db.QueryRowContext(ctx, `SELECT `+tokenCols+` FROM api_tokens WHERE token_hash = ?`, tokenHash))
}

func (r *Tokens) List(ctx context.Context) ([]domain.APIToken, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+tokenCols+` FROM api_tokens ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.APIToken
	for rows.Next() {
		t, err := scanToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *Tokens) Delete(ctx context.Context, id string) error {
	return affected(r.db.ExecContext(ctx, `DELETE FROM api_tokens WHERE id = ?`, id))
}

func (r *Tokens) Touch(ctx context.Context, id string, at time.Time) error {
	_, err := r.db.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, ms(at), id)
	return mapErr(err)
}
