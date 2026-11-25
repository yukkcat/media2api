package idgen

import (
	"crypto/rand"
	"fmt"
	"io"
	"sync"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/clock"
)

type Generator interface {
	New(prefix string) (string, error)
}

type ULIDGenerator struct {
	mu      sync.Mutex
	clock   clock.Clock
	entropy io.Reader
}

func NewULIDGenerator(source clock.Clock) *ULIDGenerator {
	if source == nil {
		source = clock.System{}
	}
	return &ULIDGenerator{
		clock:   source,
		entropy: ulid.Monotonic(rand.Reader, 0),
	}
}

func NewULIDGeneratorWithEntropy(source clock.Clock, entropy io.Reader) *ULIDGenerator {
	return &ULIDGenerator{clock: source, entropy: entropy}
}

func (g *ULIDGenerator) New(prefix string) (string, error) {
	if prefix == "" {
		return "", fmt.Errorf("ID prefix is required")
	}
	if g.clock == nil || g.entropy == nil {
		return "", fmt.Errorf("ID generator is not initialized")
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	id, err := ulid.New(ulid.Timestamp(g.clock.Now()), g.entropy)
	if err != nil {
		return "", fmt.Errorf("generate ULID: %w", err)
	}
	return prefix + "_" + id.String(), nil
}

var _ Generator = (*ULIDGenerator)(nil)
