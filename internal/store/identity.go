package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
)

func (s *Store) CreateUser(ctx context.Context, user domain.User) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO users(id,email,password_hash,role,disabled,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
		user.ID, user.Email, user.PasswordHash, user.Role, user.Disabled, formatTime(user.CreatedAt), formatTime(user.UpdatedAt))
	if err != nil {
		if isUnique(err) {
			return apperr.Wrap(apperr.ErrAlreadyExists, "store.CreateUser", "email already exists", err)
		}
		return fmt.Errorf("create user: %w", err)
	}
	return nil
}

func (s *Store) FindUserByEmail(ctx context.Context, email string) (domain.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,email,password_hash,role,disabled,created_at,updated_at FROM users WHERE email=?`, email)
	return scanUser(row)
}

func (s *Store) FindUserByID(ctx context.Context, id string) (domain.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id,email,password_hash,role,disabled,created_at,updated_at FROM users WHERE id=?`, id)
	return scanUser(row)
}

type rowScanner interface{ Scan(...any) error }

func scanUser(row rowScanner) (domain.User, error) {
	var user domain.User
	var created, updated string
	if err := row.Scan(&user.ID, &user.Email, &user.PasswordHash, &user.Role, &user.Disabled, &created, &updated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.User{}, apperr.NotFound("store.scanUser", "user not found")
		}
		return domain.User{}, fmt.Errorf("scan user: %w", err)
	}
	var err error
	if user.CreatedAt, err = parseTime(created); err != nil {
		return domain.User{}, err
	}
	if user.UpdatedAt, err = parseTime(updated); err != nil {
		return domain.User{}, err
	}
	return user, nil
}

func (s *Store) CreateSession(ctx context.Context, session domain.Session) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sessions(id,user_id,token_hash,expires_at,created_at) VALUES(?,?,?,?,?)`,
		session.ID, session.UserID, session.TokenHash, formatTime(session.ExpiresAt), formatTime(session.CreatedAt))
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

func (s *Store) FindSessionByTokenHash(ctx context.Context, hash string) (domain.Session, domain.User, error) {
	row := s.db.QueryRowContext(ctx, `SELECT s.id,s.user_id,s.token_hash,s.expires_at,s.revoked_at,s.created_at,
		u.id,u.email,u.password_hash,u.role,u.disabled,u.created_at,u.updated_at
		FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.token_hash=?`, hash)
	var session domain.Session
	var user domain.User
	var expires, sessionCreated, userCreated, userUpdated string
	var revoked sql.NullString
	if err := row.Scan(&session.ID, &session.UserID, &session.TokenHash, &expires, &revoked, &sessionCreated,
		&user.ID, &user.Email, &user.PasswordHash, &user.Role, &user.Disabled, &userCreated, &userUpdated); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.Session{}, domain.User{}, apperr.Wrap(apperr.ErrUnauthorized, "store.FindSessionByTokenHash", "invalid session", err)
		}
		return domain.Session{}, domain.User{}, fmt.Errorf("scan session: %w", err)
	}
	var err error
	if session.ExpiresAt, err = parseTime(expires); err != nil {
		return domain.Session{}, domain.User{}, err
	}
	if session.CreatedAt, err = parseTime(sessionCreated); err != nil {
		return domain.Session{}, domain.User{}, err
	}
	if session.RevokedAt, err = nullableTime(revoked); err != nil {
		return domain.Session{}, domain.User{}, err
	}
	if user.CreatedAt, err = parseTime(userCreated); err != nil {
		return domain.Session{}, domain.User{}, err
	}
	if user.UpdatedAt, err = parseTime(userUpdated); err != nil {
		return domain.Session{}, domain.User{}, err
	}
	return session, user, nil
}

func (s *Store) RevokeSession(ctx context.Context, hash string, at time.Time) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE sessions SET revoked_at=? WHERE token_hash=? AND revoked_at IS NULL`, formatTime(at), hash)
	if err != nil {
		return false, fmt.Errorf("revoke session: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read revoke result: %w", err)
	}
	return n == 1, nil
}

func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ? OR revoked_at IS NOT NULL`, formatTime(now))
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read delete count: %w", err)
	}
	return n, nil
}

func isUnique(err error) bool {
	return err != nil && (contains(err.Error(), "UNIQUE constraint failed") || contains(err.Error(), "constraint failed"))
}

func contains(value, fragment string) bool {
	for i := 0; i+len(fragment) <= len(value); i++ {
		if value[i:i+len(fragment)] == fragment {
			return true
		}
	}
	return false
}
