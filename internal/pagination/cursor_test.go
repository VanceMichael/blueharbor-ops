package pagination

import (
	"errors"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
)

func TestCursorRoundTrip(t *testing.T) {
	want := Cursor{Timestamp: time.Date(2026, 8, 27, 9, 30, 0, 0, time.UTC), ID: "inc_001", Direction: "next"}
	encoded, err := Encode(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("got=%+v want=%+v", got, want)
	}
}

func TestCursorValidation(t *testing.T) {
	for _, cursor := range []Cursor{{}, {Timestamp: time.Now(), ID: "x", Direction: "sideways"}, {Timestamp: time.Now(), Direction: "next"}} {
		if _, err := Encode(cursor); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("cursor=%+v err=%v", cursor, err)
		}
	}
	for _, value := range []string{"", "not-base64", "e30"} {
		if _, err := Decode(value); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("value=%q err=%v", value, err)
		}
	}
}

func TestBuildReturnsBoundaryCursors(t *testing.T) {
	type item struct {
		ID string
		At time.Time
	}
	now := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	items := []item{{"a", now}, {"b", now.Add(time.Minute)}}
	result, err := Build(items, func(i item) time.Time { return i.At }, func(i item) string { return i.ID })
	if err != nil {
		t.Fatal(err)
	}
	previous, _ := Decode(result.Previous)
	next, _ := Decode(result.Next)
	if previous.ID != "a" || previous.Direction != "previous" {
		t.Fatalf("previous=%+v", previous)
	}
	if next.ID != "b" || next.Direction != "next" {
		t.Fatalf("next=%+v", next)
	}
	empty, err := Build([]item{}, func(i item) time.Time { return i.At }, func(i item) string { return i.ID })
	if err != nil || empty.Next != "" || empty.Previous != "" {
		t.Fatalf("empty=%+v err=%v", empty, err)
	}
}
