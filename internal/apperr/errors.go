package apperr

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrInvalid       = errors.New("invalid input")
	ErrNotFound      = errors.New("not found")
	ErrConflict      = errors.New("conflict")
	ErrUnauthorized  = errors.New("unauthorized")
	ErrForbidden     = errors.New("forbidden")
	ErrExpired       = errors.New("expired")
	ErrCancelled     = errors.New("cancelled")
	ErrUnavailable   = errors.New("unavailable")
	ErrInvariant     = errors.New("invariant violation")
	ErrAlreadyExists = errors.New("already exists")
)

type Error struct {
	Kind    error
	Op      string
	Message string
	Cause   error
}

func (e *Error) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Op, e.Message)
	}
	if e.Cause != nil {
		return fmt.Sprintf("%s: %v", e.Op, e.Cause)
	}
	return fmt.Sprintf("%s: %v", e.Op, e.Kind)
}

func (e *Error) Unwrap() error {
	if e.Cause != nil {
		return e.Cause
	}
	return e.Kind
}

func (e *Error) Is(target error) bool {
	return errors.Is(e.Kind, target) || errors.Is(e.Cause, target)
}

func Wrap(kind error, op, message string, cause error) error {
	return &Error{Kind: kind, Op: op, Message: message, Cause: cause}
}

func Invalid(op, message string) error  { return Wrap(ErrInvalid, op, message, nil) }
func NotFound(op, message string) error { return Wrap(ErrNotFound, op, message, nil) }
func Conflict(op, message string) error { return Wrap(ErrConflict, op, message, nil) }

func Flatten(op string, err error) error {
	if err == nil {
		return nil
	}
	parts := []string{strings.TrimSpace(op), strings.TrimSpace(err.Error())}
	message := strings.Join(parts, ": ")
	return errors.New(message)
}

func PublicCode(err error) string {
	switch {
	case errors.Is(err, ErrInvalid):
		return "invalid_request"
	case errors.Is(err, ErrUnauthorized):
		return "unauthorized"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrConflict), errors.Is(err, ErrAlreadyExists):
		return "conflict"
	case errors.Is(err, ErrExpired):
		return "expired"
	case errors.Is(err, ErrCancelled):
		return "cancelled"
	case errors.Is(err, ErrUnavailable):
		return "unavailable"
	default:
		return "internal_error"
	}
}

func HTTPStatus(err error) int {
	switch PublicCode(err) {
	case "invalid_request":
		return 400
	case "unauthorized", "expired":
		return 401
	case "forbidden":
		return 403
	case "not_found":
		return 404
	case "conflict":
		return 409
	case "cancelled":
		return 408
	case "unavailable":
		return 503
	default:
		return 500
	}
}
