package apperr

import (
	"errors"
	"testing"
)

func TestErrorPreservesKindAndCause(t *testing.T) {
	cause := errors.New("disk closed")
	err := Wrap(ErrUnavailable, "store.write", "database unavailable", cause)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatal("kind was not preserved")
	}
	if !errors.Is(err, cause) {
		t.Fatal("cause was not preserved")
	}
	if err.Error() != "store.write: database unavailable" {
		t.Fatalf("text=%q", err.Error())
	}
}

func TestPublicMappings(t *testing.T) {
	tests := []struct {
		err    error
		code   string
		status int
	}{{ErrInvalid, "invalid_request", 400}, {ErrUnauthorized, "unauthorized", 401}, {ErrForbidden, "forbidden", 403}, {ErrNotFound, "not_found", 404}, {ErrConflict, "conflict", 409}, {ErrExpired, "expired", 401}, {ErrCancelled, "cancelled", 408}, {ErrUnavailable, "unavailable", 503}, {errors.New("x"), "internal_error", 500}}
	for _, test := range tests {
		if got := PublicCode(test.err); got != test.code {
			t.Fatalf("code=%s want=%s", got, test.code)
		}
		if got := HTTPStatus(test.err); got != test.status {
			t.Fatalf("status=%d want=%d", got, test.status)
		}
	}
}

func TestConstructors(t *testing.T) {
	if !errors.Is(Invalid("x", "bad"), ErrInvalid) {
		t.Fatal("Invalid kind")
	}
	if !errors.Is(NotFound("x", "missing"), ErrNotFound) {
		t.Fatal("NotFound kind")
	}
	if !errors.Is(Conflict("x", "stale"), ErrConflict) {
		t.Fatal("Conflict kind")
	}
}
