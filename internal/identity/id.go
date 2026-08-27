package identity

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

type Generator interface {
	New(prefix string) (string, error)
}

type Random struct{}

func (Random) New(prefix string) (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate random id: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}

type Sequence struct{ Next int }

func (s *Sequence) New(prefix string) (string, error) {
	s.Next++
	return fmt.Sprintf("%s_%06d", prefix, s.Next), nil
}
