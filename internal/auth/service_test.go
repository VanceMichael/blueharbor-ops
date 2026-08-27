package auth

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/domain"
	"github.com/VanceMichael/blueharbor-ops/internal/identity"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

func authFixture(t *testing.T) (*Service, *clock.Fixed, *store.Store) {
	t.Helper()
	clk := clock.NewFixed(time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC))
	repo, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })
	return New(repo, &identity.Sequence{}, clk, time.Hour), clk, repo
}

func TestCreateLoginAuthenticateLogoutLifecycle(t *testing.T) {
	s, _, _ := authFixture(t)
	ctx := context.Background()
	user, err := s.CreateUser(ctx, " Inspector@Example.Test ", "SecurePassword123", domain.RoleInspector)
	if err != nil {
		t.Fatal(err)
	}
	if user.Email != "inspector@example.test" || user.PasswordHash != "" || user.Role != domain.RoleInspector {
		t.Fatalf("user=%+v", user)
	}
	login, err := s.Login(ctx, "inspector@example.test", "SecurePassword123")
	if err != nil {
		t.Fatal(err)
	}
	if len(login.Token) < 32 || login.Actor.UserID != user.ID {
		t.Fatalf("login=%+v", login)
	}
	actor, err := s.Authenticate(ctx, login.Token)
	if err != nil {
		t.Fatal(err)
	}
	if actor != login.Actor {
		t.Fatalf("actor=%+v", actor)
	}
	if err := s.Logout(ctx, login.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Authenticate(ctx, login.Token); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatalf("after logout error=%v", err)
	}
	if err := s.Logout(ctx, login.Token); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatalf("second logout error=%v", err)
	}
}

func TestExpiredSessionIsRejectedAndCleaned(t *testing.T) {
	s, clk, _ := authFixture(t)
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "operator@example.test", "SecurePassword123", domain.RoleOperator); err != nil {
		t.Fatal(err)
	}
	login, err := s.Login(ctx, "operator@example.test", "SecurePassword123")
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Hour)
	if _, err := s.Authenticate(ctx, login.Token); !errors.Is(err, apperr.ErrExpired) {
		t.Fatalf("error=%v", err)
	}
	count, err := s.Cleanup(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("deleted=%d", count)
	}
	if _, err := s.Authenticate(ctx, login.Token); !errors.Is(err, apperr.ErrUnauthorized) {
		t.Fatalf("after cleanup error=%v", err)
	}
}

func TestLoginRejectsWrongCredentials(t *testing.T) {
	s, _, _ := authFixture(t)
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "user@example.test", "SecurePassword123", domain.RoleOperator); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ email, password string }{{"missing@example.test", "SecurePassword123"}, {"user@example.test", "wrong-password"}, {"not-an-email", "anything"}} {
		if _, err := s.Login(ctx, test.email, test.password); !errors.Is(err, apperr.ErrUnauthorized) {
			t.Fatalf("login %q error=%v", test.email, err)
		}
	}
}

func TestCreateUserValidatesIdentityData(t *testing.T) {
	s, _, _ := authFixture(t)
	ctx := context.Background()
	tests := []struct {
		email, password string
		role            domain.Role
	}{{"bad", "SecurePassword123", domain.RoleOperator}, {"a@example.test", "short", domain.RoleOperator}, {"b@example.test", "alllowercase123", domain.RoleOperator}, {"c@example.test", "NoNumbersHere", domain.RoleOperator}, {"d@example.test", "SecurePassword123", domain.Role("viewer")}}
	for _, test := range tests {
		if _, err := s.CreateUser(ctx, test.email, test.password, test.role); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("input=%+v error=%v", test, err)
		}
	}
}

func TestEnsureBootstrapIsIdempotent(t *testing.T) {
	s, _, repo := authFixture(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := s.EnsureBootstrap(ctx, "coordinator@example.test", "SecurePassword123"); err != nil {
			t.Fatal(err)
		}
	}
	user, err := repo.FindUserByEmail(ctx, "coordinator@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if user.Role != domain.RoleCoordinator {
		t.Fatalf("role=%s", user.Role)
	}
}

func TestAuthenticationRejectsMalformedTokens(t *testing.T) {
	s, _, _ := authFixture(t)
	for _, token := range []string{"", "short", "Bearer not-a-token"} {
		if _, err := s.Authenticate(context.Background(), token); !errors.Is(err, apperr.ErrUnauthorized) {
			t.Fatalf("token=%q error=%v", token, err)
		}
	}
}
