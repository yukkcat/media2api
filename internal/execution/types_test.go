package execution

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestRouteCooldownErrorPreservesExactRetryDeadline(t *testing.T) {
	retryAt := time.Date(2026, time.September, 3, 10, 11, 12, 345678900, time.FixedZone("CST", 8*60*60))
	err := fmt.Errorf("prepare Attempt: %w", NewRouteCooldownError(retryAt))

	if !errors.Is(err, ErrRoutesCooling) {
		t.Fatalf("error = %v, want ErrRoutesCooling", err)
	}
	got, found := RouteCooldownRetryAt(err)
	if !found || !got.Equal(retryAt) || got.Location() != time.UTC {
		t.Fatalf("RouteCooldownRetryAt() = %s found:%t location:%s, want %s in UTC", got, found, got.Location(), retryAt.UTC())
	}
}

func TestRouteCooldownRetryAtRejectsUnstructuredOrEmptyErrors(t *testing.T) {
	for _, err := range []error{ErrRoutesCooling, NewRouteCooldownError(time.Time{})} {
		if retryAt, found := RouteCooldownRetryAt(err); found || !retryAt.IsZero() {
			t.Fatalf("RouteCooldownRetryAt(%v) = %s found:%t, want no deadline", err, retryAt, found)
		}
	}
}

func TestJobRetryAllowedRequiresConfiguredHTTPStatus(t *testing.T) {
	job := JobSnapshot{
		RetryPolicyFrozen:    true,
		RetryEnabled:         true,
		RetryStatusCodes:     "429,500-503",
		RetryRoutePreference: "OTHER_CHANNELS_FIRST",
	}
	for _, test := range []struct {
		status int
		want   bool
	}{
		{status: 429, want: true},
		{status: 503, want: true},
		{status: 504, want: false},
		{status: 0, want: false},
		{status: 99, want: false},
		{status: 600, want: false},
	} {
		if got := job.RetryAllowed(test.status); got != test.want {
			t.Errorf("RetryAllowed(%d) = %t, want %t", test.status, got, test.want)
		}
	}
	job.RetryEnabled = false
	if job.RetryAllowed(503) {
		t.Fatal("RetryAllowed(503) = true with retries disabled")
	}
	job.RetryPolicyFrozen = false
	if !job.RetryAllowed(0) {
		t.Fatal("unfrozen historical job lost its legacy retry behavior")
	}
}
