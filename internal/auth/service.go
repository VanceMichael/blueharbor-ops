package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
)

type Repository interface {
	CreateUser(context.Context, domain.User) error
	FindUserByEmail(context.Context, string) (domain.User, error)
	FindSessionByTokenHash(context.Context, string) (domain.Session, domain.User, error)
	CreateSession(context.Context, domain.Session) error
	RevokeSession(context.Context, string, time.Time) (bool, error)
	DeleteExpiredSessions(context.Context, time.Time) (int64, error)
}

type Service struct {
	repo  Repository
	ids   identity.Generator
	clock clock.Clock
	ttl   time.Duration
}

type LoginResult struct {
	Token     string       `json:"token"`
	ExpiresAt time.Time    `json:"expires_at"`
	Actor     domain.Actor `json:"actor"`
}

func New(repo Repository, ids identity.Generator, clk clock.Clock, ttl time.Duration) *Service {
	return &Service{repo: repo, ids: ids, clock: clk, ttl: ttl}
}

func (s *Service) CreateUser(ctx context.Context, email, password string, role domain.Role) (domain.User, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return domain.User{}, err
	}
	if err := validatePassword(password); err != nil {
		return domain.User{}, err
	}
	if _, err := domain.ParseRole(string(role)); err != nil {
		return domain.User{}, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return domain.User{}, fmt.Errorf("hash password: %w", err)
	}
	id, err := s.ids.New("usr")
	if err != nil {
		return domain.User{}, err
	}
	now := s.clock.Now()
	user := domain.User{ID: id, Email: email, PasswordHash: string(hash), Role: role, CreatedAt: now, UpdatedAt: now}
	if err := s.repo.CreateUser(ctx, user); err != nil {
		return domain.User{}, err
	}
	user.PasswordHash = ""
	return user, nil
}

func (s *Service) EnsureBootstrap(ctx context.Context, email, password string) error {
	email, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	if _, err := s.repo.FindUserByEmail(ctx, email); err == nil {
		return nil
	}
	if _, err := s.CreateUser(ctx, email, password, domain.RoleCoordinator); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return nil
		}
		return fmt.Errorf("create bootstrap coordinator: %w", err)
	}
	return nil
}

func (s *Service) Login(ctx context.Context, email, password string) (LoginResult, error) {
	email, err := normalizeEmail(email)
	if err != nil {
		return LoginResult{}, apperr.Wrap(apperr.ErrUnauthorized, "auth.Login", "invalid credentials", err)
	}
	user, err := s.repo.FindUserByEmail(ctx, email)
	if err != nil {
		return LoginResult{}, apperr.Wrap(apperr.ErrUnauthorized, "auth.Login", "invalid credentials", err)
	}
	if user.Disabled {
		return LoginResult{}, apperr.Wrap(apperr.ErrForbidden, "auth.Login", "account disabled", nil)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)); err != nil {
		return LoginResult{}, apperr.Wrap(apperr.ErrUnauthorized, "auth.Login", "invalid credentials", err)
	}
	token, err := newToken()
	if err != nil {
		return LoginResult{}, err
	}
	sessionID, err := s.ids.New("ses")
	if err != nil {
		return LoginResult{}, err
	}
	now := s.clock.Now()
	session := domain.Session{ID: sessionID, UserID: user.ID, TokenHash: tokenHash(token), ExpiresAt: now.Add(s.ttl), CreatedAt: now}
	if err := s.repo.CreateSession(ctx, session); err != nil {
		return LoginResult{}, err
	}
	return LoginResult{Token: token, ExpiresAt: session.ExpiresAt, Actor: domain.Actor{UserID: user.ID, Email: user.Email, Role: user.Role}}, nil
}

func (s *Service) Authenticate(ctx context.Context, token string) (domain.Actor, error) {
	if len(token) < 32 {
		return domain.Actor{}, apperr.Wrap(apperr.ErrUnauthorized, "auth.Authenticate", "missing or invalid token", nil)
	}
	session, user, err := s.repo.FindSessionByTokenHash(ctx, tokenHash(token))
	if err != nil {
		return domain.Actor{}, err
	}
	if session.RevokedAt != nil {
		return domain.Actor{}, apperr.Wrap(apperr.ErrUnauthorized, "auth.Authenticate", "session revoked", nil)
	}
	if !s.clock.Now().Before(session.ExpiresAt) {
		return domain.Actor{}, apperr.Wrap(apperr.ErrExpired, "auth.Authenticate", "session expired", nil)
	}
	if user.Disabled {
		return domain.Actor{}, apperr.Wrap(apperr.ErrForbidden, "auth.Authenticate", "account disabled", nil)
	}
	return domain.Actor{UserID: user.ID, Email: user.Email, Role: user.Role}, nil
}

func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return apperr.Wrap(apperr.ErrUnauthorized, "auth.Logout", "session token required", nil)
	}
	revoked, err := s.repo.RevokeSession(ctx, tokenHash(token), s.clock.Now())
	if err != nil {
		return err
	}
	if !revoked {
		return apperr.Wrap(apperr.ErrUnauthorized, "auth.Logout", "session is not active", nil)
	}
	return nil
}

func (s *Service) Cleanup(ctx context.Context) (int64, error) {
	return s.repo.DeleteExpiredSessions(ctx, s.clock.Now())
}

func normalizeEmail(value string) (string, error) {
	value = strings.ToLower(strings.TrimSpace(value))
	address, err := mail.ParseAddress(value)
	if err != nil || address.Address != value {
		return "", apperr.Invalid("auth.normalizeEmail", "valid email is required")
	}
	return value, nil
}

func validatePassword(value string) error {
	if len(value) < 12 || len(value) > 128 {
		return apperr.Invalid("auth.validatePassword", "password must contain 12 to 128 characters")
	}
	var upper, lower, digit bool
	for _, r := range value {
		if r >= 'A' && r <= 'Z' {
			upper = true
		}
		if r >= 'a' && r <= 'z' {
			lower = true
		}
		if r >= '0' && r <= '9' {
			digit = true
		}
	}
	if !upper || !lower || !digit {
		return apperr.Invalid("auth.validatePassword", "password must include uppercase, lowercase and number")
	}
	return nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate session token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
