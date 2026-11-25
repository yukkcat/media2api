// Package routing owns the bounded, deterministic policy used to order model
// Route Candidates before an Attempt freezes its Channel and current Key.
package routing

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

const (
	// PolicyRevision is persisted in routing evidence whenever the ordering
	// algorithm becomes part of an Attempt decision.
	PolicyRevision = "weighted-priority/v1"

	// MaxCandidates matches the maximum associations saved by model management.
	// All configured candidates within that bound participate in routing.
	MaxCandidates = 100
)

// Candidate attaches routing policy metadata to a caller-owned value. Lower
// Priority values are exhausted first; Weight applies only within one equal
// Priority tier. Identity must be stable and unique within the evaluation.
type Candidate[T any] struct {
	Identity string
	Priority int
	Weight   int
	Value    T
}

// Order returns a deterministic weighted order without mutating candidates.
// The first element is the selected candidate; later elements are the bounded
// failover order. Candidate input order never affects the result.
func Order[T any](seed, namespace string, candidates []Candidate[T]) ([]Candidate[T], error) {
	if strings.TrimSpace(seed) == "" {
		return nil, fmt.Errorf("routing seed is required")
	}
	if strings.TrimSpace(namespace) == "" {
		return nil, fmt.Errorf("routing namespace is required")
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	if len(candidates) > MaxCandidates {
		return nil, fmt.Errorf("routing candidates exceed the maximum of %d", MaxCandidates)
	}

	orderedInput := append([]Candidate[T](nil), candidates...)
	seen := make(map[string]struct{}, len(orderedInput))
	for index, candidate := range orderedInput {
		candidate.Identity = strings.TrimSpace(candidate.Identity)
		if candidate.Identity == "" {
			return nil, fmt.Errorf("routing candidate %d has no identity", index)
		}
		if candidate.Priority < 0 {
			return nil, fmt.Errorf("routing candidate %q has negative priority", candidate.Identity)
		}
		if candidate.Weight < 1 {
			return nil, fmt.Errorf("routing candidate %q has non-positive weight", candidate.Identity)
		}
		if _, exists := seen[candidate.Identity]; exists {
			return nil, fmt.Errorf("routing candidate identity %q is duplicated", candidate.Identity)
		}
		seen[candidate.Identity] = struct{}{}
		orderedInput[index] = candidate
	}
	sort.Slice(orderedInput, func(left, right int) bool {
		if orderedInput[left].Priority != orderedInput[right].Priority {
			return orderedInput[left].Priority < orderedInput[right].Priority
		}
		return orderedInput[left].Identity < orderedInput[right].Identity
	})

	result := make([]Candidate[T], 0, len(orderedInput))
	for start := 0; start < len(orderedInput); {
		end := start + 1
		for end < len(orderedInput) && orderedInput[end].Priority == orderedInput[start].Priority {
			end++
		}
		tier, err := orderTier(seed, namespace, orderedInput[start:end])
		if err != nil {
			return nil, err
		}
		result = append(result, tier...)
		start = end
	}
	return result, nil
}

func orderTier[T any](seed, namespace string, candidates []Candidate[T]) ([]Candidate[T], error) {
	pool := append([]Candidate[T](nil), candidates...)
	result := make([]Candidate[T], 0, len(pool))
	priority := pool[0].Priority
	for round := 0; len(pool) > 0; round++ {
		var total uint64
		for _, candidate := range pool {
			weight := uint64(candidate.Weight)
			if total > ^uint64(0)-weight {
				return nil, fmt.Errorf("routing weight total overflows for priority %d", priority)
			}
			total += weight
		}
		draw := uniform(seed, namespace, priority, round, total)
		selected := 0
		for index, candidate := range pool {
			weight := uint64(candidate.Weight)
			if draw < weight {
				selected = index
				break
			}
			draw -= weight
		}
		result = append(result, pool[selected])
		pool = append(pool[:selected], pool[selected+1:]...)
	}
	return result, nil
}

func uniform(seed, namespace string, priority, round int, upper uint64) uint64 {
	// Rejection sampling avoids modulo bias while retaining deterministic
	// results. The retry counter is expected to remain zero in normal use.
	threshold := -upper % upper
	for retry := uint64(0); ; retry++ {
		sample := routingHash(seed, namespace, priority, round, retry)
		if sample >= threshold {
			return sample % upper
		}
	}
}

func routingHash(seed, namespace string, priority, round int, retry uint64) uint64 {
	hash := sha256.New()
	writeHashPart(hash, PolicyRevision)
	writeHashPart(hash, namespace)
	writeHashPart(hash, seed)
	var numbers [24]byte
	binary.BigEndian.PutUint64(numbers[0:8], uint64(priority))
	binary.BigEndian.PutUint64(numbers[8:16], uint64(round))
	binary.BigEndian.PutUint64(numbers[16:24], retry)
	_, _ = hash.Write(numbers[:])
	return binary.BigEndian.Uint64(hash.Sum(nil)[:8])
}

type hashWriter interface {
	Write([]byte) (int, error)
}

func writeHashPart(writer hashWriter, value string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = writer.Write(size[:])
	_, _ = writer.Write([]byte(value))
}
