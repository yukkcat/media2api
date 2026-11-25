package idgen

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/testkit"
)

func TestULIDGenerator(t *testing.T) {
	t.Parallel()

	manualClock := testkit.NewManualClock(time.Date(2026, 8, 30, 0, 0, 0, 0, time.UTC))
	entropy := bytes.NewReader(make([]byte, 32))
	generator := NewULIDGeneratorWithEntropy(manualClock, entropy)

	id, err := generator.New("job")
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if !strings.HasPrefix(id, "job_") || len(id) != len("job_")+26 {
		t.Fatalf("unexpected typed ULID: %q", id)
	}
}

func TestULIDGeneratorRequiresPrefix(t *testing.T) {
	t.Parallel()

	generator := NewULIDGenerator(testkit.NewManualClock(time.Now()))
	if _, err := generator.New(""); err == nil {
		t.Fatal("empty prefix should be rejected")
	}
}
