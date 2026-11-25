package scheduling

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
)

func TestReservationPolicyValidationIsBounded(t *testing.T) {
	t.Parallel()
	if err := DefaultReservationPolicy().Validate(); err != nil {
		t.Fatalf("DefaultReservationPolicy().Validate() error = %v", err)
	}
	tests := []func(*ReservationPolicy){
		func(policy *ReservationPolicy) { policy.LeaseDuration = 0 },
		func(policy *ReservationPolicy) { policy.LeaseDuration = maximumLeaseDuration + time.Millisecond },
		func(policy *ReservationPolicy) { policy.MaximumStaleItems = 0 },
		func(policy *ReservationPolicy) { policy.MaximumExpiredLeases = maximumReservationBatch + 1 },
		func(policy *ReservationPolicy) { policy.MaximumDelayedPromotes = 0 },
		func(policy *ReservationPolicy) { policy.MaximumHighPriorityRun = 0 },
	}
	for index, mutate := range tests {
		policy := DefaultReservationPolicy()
		mutate(&policy)
		if err := policy.Validate(); err == nil {
			t.Errorf("case %d: Validate() unexpectedly succeeded", index)
		}
	}
}

func TestReservationRequiresMatchingLeaseIdentity(t *testing.T) {
	t.Parallel()
	reservation := validReservation()
	if err := reservation.Validate(); err != nil {
		t.Fatalf("valid reservation error = %v", err)
	}
	reservation.Lease.OutboxID = testULID(10, "z")
	if err := reservation.Validate(); err == nil {
		t.Fatal("Validate() accepted a mismatched lease")
	}
}

func TestPermitRequestCanonicalizesAndRejectsDuplicateDimensions(t *testing.T) {
	t.Parallel()
	request := validPermitRequest()
	if err := request.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	got := request.CanonicalPermits()
	want := []RemotePermit{request.Permits[1], request.Permits[0]}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CanonicalPermits() = %+v, want %+v", got, want)
	}
	request.Permits = append(request.Permits, request.Permits[0])
	if err := request.Validate(); err == nil {
		t.Fatal("Validate() accepted a duplicate permit dimension")
	}
}

func TestSchedulingErrorsSupportStableClassification(t *testing.T) {
	t.Parallel()
	wrapped := []error{
		ErrSchedulerEpochNotReady,
		ErrActionLeaseLost,
		ErrActionLeaseCorrupt,
		ErrSchedulerProjectionCorrupt,
		ErrRemotePermitStateCorrupt,
		ErrRemotePermitCapacity,
		ErrInvalidSchedulingResponse,
	}
	for _, target := range wrapped {
		if !errors.Is(errors.Join(errors.New("transport"), target), target) {
			t.Fatalf("errors.Is() did not find %v", target)
		}
	}
}

func validReservation() Reservation {
	item := validWorkItem()
	reservedAt := time.Now().UTC().Truncate(time.Millisecond)
	return Reservation{
		Item: item,
		Lease: ActionLease{
			Domain:     "m2a:{img:000}",
			JobID:      item.JobID,
			OutboxID:   item.OutboxID,
			JobVersion: item.JobVersion,
			Token:      strings.Repeat("A", 43),
			ExpiresAt:  reservedAt.Add(30 * time.Second),
		},
		ReservedAt: reservedAt,
	}
}

func validPermitRequest() PermitRequest {
	return PermitRequest{
		Domain:    "m2a:{img:000}",
		AttemptID: testULID(20, "d"),
		Permits: []RemotePermit{
			{Scope: PermitScopePublicModel, ScopeID: testULID(21, "e"), Limit: 0},
			{Scope: PermitScopeChannel, ScopeID: testULID(22, "f"), Limit: 2},
		},
	}
}

func testULID(milliseconds int64, entropy string) string {
	return ulid.MustNew(ulid.Timestamp(time.UnixMilli(milliseconds)), strings.NewReader(strings.Repeat(entropy, 16))).String()
}

func TestOnlyChannelsCanLimitConcurrency(t *testing.T) {
	for _, scope := range []PermitScope{PermitScopePublicModel, PermitScopeChannelModel} {
		permit := RemotePermit{Scope: scope, ScopeID: testULID(21, "e")}
		if err := permit.Validate(); err != nil {
			t.Fatal(err)
		}
		permit.Limit = 1
		if err := permit.Validate(); err == nil {
			t.Fatalf("%s accepted a concurrency cap", scope)
		}
	}
	for _, scope := range []PermitScope{"tenant", "client-key", "credential"} {
		if (RemotePermit{Scope: scope, ScopeID: testULID(21, "e")}).Validate() == nil {
			t.Fatalf("obsolete scope %s accepted", scope)
		}
	}
}
