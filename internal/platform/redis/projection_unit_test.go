package redis

import (
	"errors"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestNewLeaseTokenUsesRawBase64URLForThirtyTwoRandomBytes(t *testing.T) {
	t.Parallel()
	first, err := newLeaseToken()
	if err != nil {
		t.Fatalf("newLeaseToken() error = %v", err)
	}
	second, err := newLeaseToken()
	if err != nil {
		t.Fatalf("second newLeaseToken() error = %v", err)
	}
	if len(first) != 43 || strings.Contains(first, "=") || first == second {
		t.Fatalf("lease tokens are invalid or repeated: %q %q", first, second)
	}
}

func TestParseMachineReplyRejectsMalformedProtocol(t *testing.T) {
	t.Parallel()
	for index, value := range []any{
		"RESERVED",
		[]any{"RESERVED"},
		[]any{"RESERVED", "not-a-timestamp"},
		[]any{"RESERVED", "1", nil},
		[]any{"", "1"},
	} {
		if _, err := parseMachineReply(value); !errors.Is(err, scheduling.ErrInvalidSchedulingResponse) {
			t.Errorf("case %d error = %v, want ErrInvalidSchedulingResponse", index, err)
		}
	}
}

func TestSchedulingMachineCodesMapToStableErrors(t *testing.T) {
	t.Parallel()
	tests := map[string]error{
		"EPOCH_NOT_READY":    scheduling.ErrSchedulerEpochNotReady,
		"LEASE_LOST":         scheduling.ErrActionLeaseLost,
		"CORRUPT_LEASE":      scheduling.ErrActionLeaseCorrupt,
		"CORRUPT_PROJECTION": scheduling.ErrSchedulerProjectionCorrupt,
		"CORRUPT_PERMIT":     scheduling.ErrRemotePermitStateCorrupt,
	}
	for code, want := range tests {
		if err := mapSchedulingCode(code); !errors.Is(err, want) {
			t.Errorf("mapSchedulingCode(%q) = %v, want %v", code, err, want)
		}
	}
}
