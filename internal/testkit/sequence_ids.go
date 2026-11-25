package testkit

import (
	"fmt"
	"sync"
)

type SequenceIDs struct {
	mu   sync.Mutex
	next uint64
}

func (g *SequenceIDs) New(prefix string) (string, error) {
	if prefix == "" {
		return "", fmt.Errorf("ID prefix is required")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	return fmt.Sprintf("%s_test_%06d", prefix, g.next), nil
}
