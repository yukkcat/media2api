package routing

import (
	"fmt"
	"reflect"
	"testing"
)

func TestOrderRespectsPriorityBeforeWeight(t *testing.T) {
	t.Parallel()

	candidates := []Candidate[string]{
		{Identity: "fallback", Priority: 1, Weight: 1_000_000, Value: "fallback"},
		{Identity: "primary-b", Priority: 0, Weight: 1, Value: "primary-b"},
		{Identity: "primary-a", Priority: 0, Weight: 1, Value: "primary-a"},
	}
	ordered, err := Order("attempt-1", "channel", candidates)
	if err != nil {
		t.Fatalf("Order() error = %v", err)
	}
	if len(ordered) != 3 || ordered[0].Priority != 0 || ordered[1].Priority != 0 || ordered[2].Value != "fallback" {
		t.Fatalf("Order() = %+v, want the complete priority-zero tier before fallback", ordered)
	}
}

func TestOrderIsStableAcrossInputOrder(t *testing.T) {
	t.Parallel()

	left := []Candidate[string]{
		{Identity: "a", Priority: 0, Weight: 1, Value: "a"},
		{Identity: "b", Priority: 0, Weight: 3, Value: "b"},
		{Identity: "c", Priority: 0, Weight: 2, Value: "c"},
	}
	right := []Candidate[string]{left[2], left[0], left[1]}
	want, err := Order("attempt-2", "channel", left)
	if err != nil {
		t.Fatalf("Order(left) error = %v", err)
	}
	got, err := Order("attempt-2", "channel", right)
	if err != nil {
		t.Fatalf("Order(right) error = %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Order() changed with input order: got %+v want %+v", got, want)
	}
	if !reflect.DeepEqual(left, []Candidate[string]{
		{Identity: "a", Priority: 0, Weight: 1, Value: "a"},
		{Identity: "b", Priority: 0, Weight: 3, Value: "b"},
		{Identity: "c", Priority: 0, Weight: 2, Value: "c"},
	}) {
		t.Fatal("Order() mutated caller-owned candidates")
	}
}

func TestOrderAppliesWeightWithinPriorityTier(t *testing.T) {
	t.Parallel()

	candidates := []Candidate[string]{
		{Identity: "light", Priority: 0, Weight: 1, Value: "light"},
		{Identity: "heavy", Priority: 0, Weight: 3, Value: "heavy"},
	}
	const samples = 4096
	heavy := 0
	for index := 0; index < samples; index++ {
		ordered, err := Order(fmt.Sprintf("attempt-%d", index), "channel", candidates)
		if err != nil {
			t.Fatalf("Order(%d) error = %v", index, err)
		}
		if ordered[0].Value == "heavy" {
			heavy++
		}
	}
	if heavy < 2850 || heavy > 3300 {
		t.Fatalf("heavy candidate selected %d/%d times, want approximately 75%%", heavy, samples)
	}
}

func TestOrderValidatesBoundedCandidateSet(t *testing.T) {
	t.Parallel()

	valid := Candidate[string]{Identity: "a", Priority: 0, Weight: 1}
	tests := []struct {
		name       string
		seed       string
		namespace  string
		candidates []Candidate[string]
	}{
		{name: "missing seed", namespace: "channel", candidates: []Candidate[string]{valid}},
		{name: "missing namespace", seed: "attempt", candidates: []Candidate[string]{valid}},
		{name: "missing identity", seed: "attempt", namespace: "channel", candidates: []Candidate[string]{{Priority: 0, Weight: 1}}},
		{name: "negative priority", seed: "attempt", namespace: "channel", candidates: []Candidate[string]{{Identity: "a", Priority: -1, Weight: 1}}},
		{name: "zero weight", seed: "attempt", namespace: "channel", candidates: []Candidate[string]{{Identity: "a", Priority: 0}}},
		{name: "duplicate identity", seed: "attempt", namespace: "channel", candidates: []Candidate[string]{valid, valid}},
	}
	tooMany := make([]Candidate[string], MaxCandidates+1)
	for index := range tooMany {
		tooMany[index] = Candidate[string]{Identity: fmt.Sprintf("candidate-%d", index), Weight: 1}
	}
	tests = append(tests, struct {
		name       string
		seed       string
		namespace  string
		candidates []Candidate[string]
	}{name: "too many", seed: "attempt", namespace: "channel", candidates: tooMany})

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Order(test.seed, test.namespace, test.candidates); err == nil {
				t.Fatal("Order() accepted invalid candidates")
			}
		})
	}
}

func TestOrderEmptySetIsValid(t *testing.T) {
	t.Parallel()

	ordered, err := Order[string]("attempt", "channel", nil)
	if err != nil {
		t.Fatalf("Order() error = %v", err)
	}
	if ordered != nil {
		t.Fatalf("Order() = %+v, want nil", ordered)
	}
}
