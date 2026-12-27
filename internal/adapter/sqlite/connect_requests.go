package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/dylan-jung/cabinet/internal/domain"
)

type ConnectRequests struct{ db *sql.DB }

func (c *ConnectRequests) Insert(ctx context.Context, r domain.ConnectRequest) error {
	_, err := c.db.ExecContext(ctx, `INSERT INTO connect_requests
		(id, service, space, access, return_url, code, claim_hash, origin, state, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Service, r.Space, r.Access, r.ReturnURL, r.Code, r.ClaimHash, r.From, r.State, ms(r.CreatedAt), ms(r.ExpiresAt))
	return mapErr(err)
}

func (c *ConnectRequests) Get(ctx context.Context, id string) (domain.ConnectRequest, error) {
	var (
		r                     domain.ConnectRequest
		created, expires, ttl int64
	)
	err := c.db.QueryRowContext(ctx, `SELECT id, service, space, access, return_url, code, claim_hash, origin, state,
		created_at, expires_at, space_id, granted, token_ttl FROM connect_requests WHERE id = ?`, id).
		Scan(&r.ID, &r.Service, &r.Space, &r.Access, &r.ReturnURL, &r.Code, &r.ClaimHash, &r.From, &r.State,
			&created, &expires, &r.SpaceID, &r.Granted, &ttl)
	if err != nil {
		return domain.ConnectRequest{}, mapErr(err)
	}
	r.CreatedAt, r.ExpiresAt, r.TokenTTL = fromMs(created), fromMs(expires), time.Duration(ttl)*time.Millisecond
	return r, nil
}

func (c *ConnectRequests) Decide(ctx context.Context, r domain.ConnectRequest) error {
	res, err := c.db.ExecContext(ctx, `UPDATE connect_requests SET state = ?, space_id = ?, granted = ?, token_ttl = ?
		WHERE id = ? AND state = ?`, r.State, r.SpaceID, r.Granted, r.TokenTTL.Milliseconds(), r.ID, domain.ConnectPending)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: this request has already been decided", domain.ErrConflict)
	}
	return nil
}

func (c *ConnectRequests) Claim(ctx context.Context, id string) error {
	res, err := c.db.ExecContext(ctx, `UPDATE connect_requests SET state = ? WHERE id = ? AND state = ?`,
		domain.ConnectClaimed, id, domain.ConnectApproved)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.ErrGone
	}
	return nil
}

func (c *ConnectRequests) Open(ctx context.Context, from string, now time.Time) (all, same int, err error) {
	err = c.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(origin = ?), 0) FROM connect_requests
		WHERE state = ? AND expires_at > ?`, from, domain.ConnectPending, ms(now)).Scan(&all, &same)
	return all, same, err
}

func (c *ConnectRequests) DeleteBefore(ctx context.Context, t time.Time) error {
	_, err := c.db.ExecContext(ctx, `DELETE FROM connect_requests WHERE expires_at < ?`, ms(t))
	return err
}
