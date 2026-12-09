package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Session is a logged-in admin session.
type Session struct {
	TokenHash string
	CSRFToken string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// CreateSession stores a session.
func (d *DB) CreateSession(ctx context.Context, s *Session) error {
	_, err := d.sql.ExecContext(ctx, `INSERT INTO sessions (token_hash, csrf_token, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		s.TokenHash, s.CSRFToken, s.CreatedAt.Unix(), s.ExpiresAt.Unix())
	return err
}

// GetSession returns a non-expired session.
func (d *DB) GetSession(ctx context.Context, tokenHash string) (*Session, error) {
	var s Session
	var created, expires int64
	err := d.sql.QueryRowContext(ctx, `SELECT token_hash, csrf_token, created_at, expires_at FROM sessions WHERE token_hash = ? AND expires_at > ?`,
		tokenHash, d.now().Unix()).Scan(&s.TokenHash, &s.CSRFToken, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.CreatedAt, s.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(expires, 0).UTC()
	return &s, nil
}

// DeleteSession removes a session.
func (d *DB) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteExpiredSessions removes expired sessions.
func (d *DB) DeleteExpiredSessions(ctx context.Context) error {
	_, err := d.sql.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, d.now().Unix())
	return err
}
