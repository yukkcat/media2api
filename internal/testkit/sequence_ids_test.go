package testkit

import "testing"

func TestSequenceIDs(t *testing.T) {
	t.Parallel()

	generator := &SequenceIDs{}
	first, err := generator.New("job")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	second, err := generator.New("job")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if first != "job_test_000001" || second != "job_test_000002" {
		t.Fatalf("unexpected sequence: %q, %q", first, second)
	}
}
