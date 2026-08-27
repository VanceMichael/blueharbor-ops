package pagination

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
)

type Cursor struct {
	Timestamp time.Time `json:"timestamp"`
	ID        string    `json:"id"`
	Direction string    `json:"direction"`
}

func Encode(cursor Cursor) (string, error) {
	if cursor.Timestamp.IsZero() || cursor.ID == "" {
		return "", apperr.Invalid("pagination.Encode", "cursor timestamp and id are required")
	}
	if cursor.Direction != "next" && cursor.Direction != "previous" {
		return "", apperr.Invalid("pagination.Encode", "cursor direction is invalid")
	}
	payload, err := json.Marshal(cursor)
	if err != nil {
		return "", fmt.Errorf("encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func Decode(value string) (Cursor, error) {
	if value == "" {
		return Cursor{}, apperr.Invalid("pagination.Decode", "cursor is required")
	}
	payload, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return Cursor{}, apperr.Wrap(apperr.ErrInvalid, "pagination.Decode", "cursor is not valid base64", err)
	}
	if len(payload) > 1024 {
		return Cursor{}, apperr.Invalid("pagination.Decode", "cursor is too large")
	}
	var cursor Cursor
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return Cursor{}, apperr.Wrap(apperr.ErrInvalid, "pagination.Decode", "cursor JSON is invalid", err)
	}
	if cursor.Timestamp.IsZero() || cursor.ID == "" {
		return Cursor{}, apperr.Invalid("pagination.Decode", "cursor is incomplete")
	}
	if cursor.Direction != "next" && cursor.Direction != "previous" {
		return Cursor{}, apperr.Invalid("pagination.Decode", "cursor direction is invalid")
	}
	return cursor, nil
}

type Result[T any] struct {
	Items    []T    `json:"items"`
	Next     string `json:"next_cursor,omitempty"`
	Previous string `json:"previous_cursor,omitempty"`
}

func Build[T any](items []T, timestamp func(T) time.Time, id func(T) string) (Result[T], error) {
	result := Result[T]{Items: items}
	if len(items) == 0 {
		return result, nil
	}
	first, last := items[0], items[len(items)-1]
	previous, err := Encode(Cursor{Timestamp: timestamp(first), ID: id(first), Direction: "previous"})
	if err != nil {
		return Result[T]{}, err
	}
	next, err := Encode(Cursor{Timestamp: timestamp(last), ID: id(last), Direction: "next"})
	if err != nil {
		return Result[T]{}, err
	}
	result.Previous = previous
	result.Next = next
	return result, nil
}
