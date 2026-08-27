package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
	"github.com/VanceMichael/blueharbor-ops/internal/clock"
	"github.com/VanceMichael/blueharbor-ops/internal/store"
)

type Repository interface {
	ReserveIdempotency(context.Context, store.IdempotencyRecord) (store.IdempotencyRecord, bool, error)
	CompleteIdempotency(context.Context, string, string, int, string) error
}

type Service struct {
	repo  Repository
	clock clock.Clock
	ttl   time.Duration
}

type Reservation struct {
	Scope        string
	Key          string
	RequestHash  string
	Owned        bool
	ReplayStatus int
	ReplayBody   string
}

func New(repo Repository, clk clock.Clock, ttl time.Duration) *Service {
	return &Service{repo: repo, clock: clk, ttl: ttl}
}

func Scope(userID, method, path string) (string, error) {
	if strings.ContainsAny(userID, "\n\r") || strings.ContainsAny(method, "\n\r") || strings.ContainsAny(path, "\n\r") {
		return "", apperr.Invalid("idempotency.Scope", "scope components contain control characters")
	}
	userID = strings.TrimSpace(userID)
	method = strings.ToUpper(strings.TrimSpace(method))
	path = strings.TrimSpace(path)
	if userID == "" || method == "" || path == "" {
		return "", apperr.Invalid("idempotency.Scope", "user, method and path are required")
	}
	return userID + ":" + method + ":" + path, nil
}

func (s *Service) Reserve(ctx context.Context, scope, key string, request []byte) (Reservation, error) {
	key = strings.TrimSpace(key)
	if len(key) < 8 || len(key) > 128 {
		return Reservation{}, apperr.Invalid("idempotency.Reserve", "idempotency key must contain 8 to 128 characters")
	}
	sum := sha256.Sum256(request)
	hash := hex.EncodeToString(sum[:])
	now := s.clock.Now()
	record := store.IdempotencyRecord{Scope: scope, Key: key, RequestHash: hash, CreatedAt: now, ExpiresAt: now.Add(s.ttl)}
	existing, owned, err := s.repo.ReserveIdempotency(ctx, record)
	if err != nil {
		return Reservation{}, fmt.Errorf("reserve request identity: %w", err)
	}
	result := Reservation{Scope: scope, Key: key, RequestHash: hash, Owned: owned}
	if !owned {
		if !now.Before(existing.ExpiresAt) {
			return Reservation{}, apperr.Conflict("idempotency.Reserve", "idempotency key expired and awaits cleanup")
		}
		if existing.ResponseStatus == 0 {
			return Reservation{}, apperr.Conflict("idempotency.Reserve", "request with this key is still in progress")
		}
		result.ReplayStatus = existing.ResponseStatus
		result.ReplayBody = existing.ResponseBody
	}
	return result, nil
}

func (s *Service) Complete(ctx context.Context, reservation Reservation, status int, body []byte) error {
	if err := validateCompletion(reservation, status, body); err != nil {
		return err
	}
	if err := s.repo.CompleteIdempotency(ctx, reservation.Scope, reservation.Key, status, string(body)); err != nil {
		return fmt.Errorf("complete request identity: %w", err)
	}
	return nil
}

func (s *Service) CompleteAsync(ctx context.Context, reservation Reservation, status int, body []byte, onError func(error)) error {
	if err := validateCompletion(reservation, status, body); err != nil {
		return err
	}
	response := append([]byte(nil), body...)
	go func() {
		if err := s.repo.CompleteIdempotency(ctx, reservation.Scope, reservation.Key, status, string(response)); err != nil && onError != nil {
			onError(fmt.Errorf("complete request identity: %w", err))
		}
	}()
	return nil
}

func validateCompletion(reservation Reservation, status int, body []byte) error {
	if !reservation.Owned {
		return apperr.Conflict("idempotency.Complete", "reservation is not owned by this request")
	}
	if status < 200 || status > 599 {
		return apperr.Invalid("idempotency.Complete", "response status is invalid")
	}
	if len(body) > 1<<20 {
		return apperr.Invalid("idempotency.Complete", "response exceeds one megabyte")
	}
	return nil
}
