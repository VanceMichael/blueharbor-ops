package validation

import (
	"errors"
	"testing"
	"time"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
)

func TestTextTrimsAndCountsUnicode(t *testing.T) {
	got, err := Text("summary", "  海岸异常  ", 2, 8)
	if err != nil {
		t.Fatal(err)
	}
	if got != "海岸异常" {
		t.Fatalf("got=%q", got)
	}
}

func TestTextRejectsLengthAndControls(t *testing.T) {
	for _, value := range []string{"x", "this value is too long", "good\rbad", "zero\x00byte"} {
		if _, err := Text("field", value, 2, 8); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("value=%q error=%v", value, err)
		}
	}
}

func TestWindowRules(t *testing.T) {
	now := time.Date(2026, 8, 27, 8, 0, 0, 0, time.UTC)
	if err := Window("mission", now, now.Add(time.Hour), 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		start, end time.Time
		max        time.Duration
	}{{time.Time{}, now, time.Hour}, {now, now, time.Hour}, {now, now.Add(3 * time.Hour), 2 * time.Hour}} {
		if err := Window("mission", test.start, test.end, test.max); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("error=%v", err)
		}
	}
}

func TestURIRequiresSecureAbsoluteAddress(t *testing.T) {
	got, err := URI("evidence", " https://evidence.example.test/object/1 ")
	if err != nil || got != "https://evidence.example.test/object/1" {
		t.Fatalf("got=%q err=%v", got, err)
	}
	for _, value := range []string{"relative/path", "http://example.test/a", "https://user:pass@example.test/a", "::bad"} {
		if _, err := URI("evidence", value); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("value=%q err=%v", value, err)
		}
	}
}

func TestEnumAndPositive(t *testing.T) {
	if err := Enum("kind", "boat", "boat", "drone"); err != nil {
		t.Fatal(err)
	}
	if err := Enum("kind", "truck", "boat", "drone"); !errors.Is(err, apperr.ErrInvalid) {
		t.Fatalf("error=%v", err)
	}
	for _, value := range []int{0, -1, 11} {
		if err := Positive("capacity", value, 10); !errors.Is(err, apperr.ErrInvalid) {
			t.Fatalf("value=%d err=%v", value, err)
		}
	}
	if err := Positive("capacity", 10, 10); err != nil {
		t.Fatal(err)
	}
}
