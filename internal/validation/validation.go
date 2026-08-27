package validation

import (
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/VanceMichael/blueharbor-ops/internal/apperr"
)

func Text(field, value string, min, max int) (string, error) {
	value = strings.TrimSpace(value)
	length := utf8.RuneCountInString(value)
	if length < min || length > max {
		return "", apperr.Invalid("validation.Text", field+" length is outside accepted range")
	}
	for _, r := range value {
		if r == '\x00' || r == '\r' {
			return "", apperr.Invalid("validation.Text", field+" contains control characters")
		}
	}
	return value, nil
}

func Window(field string, start, end time.Time, maximum time.Duration) error {
	if start.IsZero() || end.IsZero() {
		return apperr.Invalid("validation.Window", field+" start and end are required")
	}
	if !end.After(start) {
		return apperr.Invalid("validation.Window", field+" end must follow start")
	}
	if maximum > 0 && end.Sub(start) > maximum {
		return apperr.Invalid("validation.Window", field+" exceeds maximum duration")
	}
	return nil
}

func URI(field, value string) (string, error) {
	value = strings.TrimSpace(value)
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", apperr.Invalid("validation.URI", field+" must be an absolute URI")
	}
	if parsed.Scheme != "https" {
		return "", apperr.Invalid("validation.URI", field+" must use https")
	}
	if parsed.User != nil {
		return "", apperr.Invalid("validation.URI", field+" must not contain credentials")
	}
	return parsed.String(), nil
}

func Enum[T comparable](field string, value T, allowed ...T) error {
	for _, candidate := range allowed {
		if value == candidate {
			return nil
		}
	}
	return apperr.Invalid("validation.Enum", field+" has an unsupported value")
}

func Positive(field string, value int, maximum int) error {
	if value <= 0 {
		return apperr.Invalid("validation.Positive", field+" must be positive")
	}
	if maximum > 0 && value > maximum {
		return apperr.Invalid("validation.Positive", field+" exceeds maximum")
	}
	return nil
}
