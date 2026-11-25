package scheduling

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	ErrSchedulerEpochNotReady     = errors.New("scheduler epoch is not ready")
	ErrActionLeaseLost            = errors.New("action lease was lost")
	ErrActionLeaseCorrupt         = errors.New("action lease is corrupt")
	ErrSchedulerProjectionCorrupt = errors.New("scheduler projection is corrupt")
	ErrRemotePermitStateCorrupt   = errors.New("remote permit state is corrupt")
	ErrRemotePermitCapacity       = errors.New("remote permit capacity is exhausted")
	ErrInvalidSchedulingResponse  = errors.New("invalid scheduling response")
)

const (
	defaultMaximumStaleItems      = 32
	defaultMaximumExpiredLeases   = 32
	defaultMaximumDelayedPromotes = 64
	defaultMaximumHighPriorityRun = 4
	maximumReservationBatch       = 1024
	maximumLeaseDuration          = 10 * time.Minute
	maximumPermitLimit            = 1_000_000
)

// ReservationPolicy bounds the work one Redis reservation script can perform.
// All time decisions in the script use Redis TIME rather than the caller clock.
type ReservationPolicy struct {
	LeaseDuration          time.Duration
	MaximumStaleItems      int
	MaximumExpiredLeases   int
	MaximumDelayedPromotes int
	MaximumHighPriorityRun int
}

func DefaultReservationPolicy() ReservationPolicy {
	return ReservationPolicy{
		LeaseDuration:          30 * time.Second,
		MaximumStaleItems:      defaultMaximumStaleItems,
		MaximumExpiredLeases:   defaultMaximumExpiredLeases,
		MaximumDelayedPromotes: defaultMaximumDelayedPromotes,
		MaximumHighPriorityRun: defaultMaximumHighPriorityRun,
	}
}

func (policy ReservationPolicy) Validate() error {
	if policy.LeaseDuration < time.Millisecond || policy.LeaseDuration > maximumLeaseDuration {
		return fmt.Errorf("action lease duration must be between %s and %s", time.Millisecond, maximumLeaseDuration)
	}
	for name, value := range map[string]int{
		"maximum stale items":        policy.MaximumStaleItems,
		"maximum expired leases":     policy.MaximumExpiredLeases,
		"maximum delayed promotions": policy.MaximumDelayedPromotes,
		"maximum high-priority run":  policy.MaximumHighPriorityRun,
	} {
		if value < 1 || value > maximumReservationBatch {
			return fmt.Errorf("%s must be between 1 and %d", name, maximumReservationBatch)
		}
	}
	return nil
}

type ReservationRequest struct {
	Domain string
	Policy ReservationPolicy
}

func (request ReservationRequest) Validate() error {
	if _, err := ParseDomain(request.Domain); err != nil {
		return err
	}
	return request.Policy.Validate()
}

// ActionLease is an unforgeable, short-lived Redis ownership record. It does
// not authorize a provider call by itself; Workers must still CAS PostgreSQL.
type ActionLease struct {
	Domain     string
	JobID      string
	OutboxID   string
	JobVersion uint64
	Token      string
	ExpiresAt  time.Time
}

func (lease ActionLease) Validate() error {
	if _, err := ParseDomain(lease.Domain); err != nil {
		return err
	}
	for name, value := range map[string]string{
		"Job ID":    lease.JobID,
		"Outbox ID": lease.OutboxID,
	} {
		if !isCanonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if lease.JobVersion < 1 {
		return fmt.Errorf("action lease Job version must be positive")
	}
	if !validLeaseToken(lease.Token) {
		return fmt.Errorf("action lease token is invalid")
	}
	if lease.ExpiresAt.IsZero() || lease.ExpiresAt.UnixMilli() < 1 {
		return fmt.Errorf("action lease expiration must be a positive Unix millisecond")
	}
	return nil
}

func validLeaseToken(token string) bool {
	if len(token) != 43 {
		return false
	}
	for _, character := range token {
		switch {
		case character >= 'A' && character <= 'Z':
		case character >= 'a' && character <= 'z':
		case character >= '0' && character <= '9':
		case character == '-' || character == '_':
		default:
			return false
		}
	}
	return true
}

type Reservation struct {
	Item       WorkItem
	Lease      ActionLease
	ReservedAt time.Time
}

func (reservation Reservation) Validate() error {
	if err := reservation.Item.Validate(); err != nil {
		return err
	}
	if err := reservation.Lease.Validate(); err != nil {
		return err
	}
	if reservation.Item.JobID != reservation.Lease.JobID ||
		reservation.Item.OutboxID != reservation.Lease.OutboxID ||
		reservation.Item.JobVersion != reservation.Lease.JobVersion {
		return fmt.Errorf("reservation Work Item and action lease do not match")
	}
	if reservation.ReservedAt.IsZero() || reservation.ReservedAt.UnixMilli() < 1 {
		return fmt.Errorf("reservation time must be a positive Unix millisecond")
	}
	if !reservation.Lease.ExpiresAt.After(reservation.ReservedAt) {
		return fmt.Errorf("action lease expiration must be after the reservation time")
	}
	return nil
}

type LeaseRenewalRequest struct {
	Lease    ActionLease
	Duration time.Duration
}

func (request LeaseRenewalRequest) Validate() error {
	if err := request.Lease.Validate(); err != nil {
		return err
	}
	if request.Duration < time.Millisecond || request.Duration > maximumLeaseDuration {
		return fmt.Errorf("action lease renewal duration must be between %s and %s", time.Millisecond, maximumLeaseDuration)
	}
	return nil
}

type AcknowledgementCode string

const (
	AcknowledgementConsumed   AcknowledgementCode = "ACKNOWLEDGED"
	AcknowledgementSuperseded AcknowledgementCode = "ACKNOWLEDGED_SUPERSEDED"
	AcknowledgementGone       AcknowledgementCode = "ACKNOWLEDGED_GONE"
)

type DelayRequest struct {
	Reservation Reservation
	AvailableAt time.Time
}

func (request DelayRequest) Validate() error {
	if err := request.Reservation.Validate(); err != nil {
		return err
	}
	if request.AvailableAt.IsZero() || request.AvailableAt.UnixMilli() < 1 {
		return fmt.Errorf("delay availability time must be a positive Unix millisecond")
	}
	return nil
}

type DelayCode string

const (
	DelayScheduled  DelayCode = "DELAYED"
	DelaySuperseded DelayCode = "DELAY_SKIPPED_SUPERSEDED"
)

// ActionQueue is the only scheduling seam a Worker may use to acquire or
// release local execution ownership. It intentionally does not expose Redis.
type ActionQueue interface {
	Reserve(context.Context, ReservationRequest) (Reservation, bool, error)
	Renew(context.Context, LeaseRenewalRequest) (ActionLease, error)
	Acknowledge(context.Context, Reservation) (AcknowledgementCode, error)
	Delay(context.Context, DelayRequest) (DelayCode, error)
}

type PermitScope string

const (
	PermitScopePublicModel  PermitScope = "public-model"
	PermitScopeChannelModel PermitScope = "channel-model"
	PermitScopeChannel      PermitScope = "channel"
)

func (scope PermitScope) Valid() bool {
	switch scope {
	case PermitScopePublicModel, PermitScopeChannelModel, PermitScopeChannel:
		return true
	default:
		return false
	}
}

type RemotePermit struct {
	Scope   PermitScope
	ScopeID string
	Limit   int
}

func (permit RemotePermit) Validate() error {
	if !permit.Scope.Valid() {
		return fmt.Errorf("remote permit scope %q is invalid", permit.Scope)
	}
	if !isCanonicalULID(permit.ScopeID) {
		return fmt.Errorf("remote permit scope ID must be a canonical ULID")
	}
	if permit.Limit < 0 || permit.Limit > maximumPermitLimit {
		return fmt.Errorf("remote permit limit must be between 0 and %d", maximumPermitLimit)
	}
	if permit.Scope != PermitScopeChannel && permit.Limit != 0 {
		return fmt.Errorf("model occupancy counters cannot configure concurrency limits")
	}
	return nil
}

type PermitRequest struct {
	Domain    string
	AttemptID string
	Permits   []RemotePermit
}

func (request PermitRequest) Validate() error {
	if _, err := ParseDomain(request.Domain); err != nil {
		return err
	}
	if !isCanonicalULID(request.AttemptID) {
		return fmt.Errorf("Attempt ID must be a canonical ULID")
	}
	if len(request.Permits) == 0 || len(request.Permits) > 8 {
		return fmt.Errorf("remote permit request must contain between 1 and 8 permits")
	}
	seen := make(map[string]struct{}, len(request.Permits))
	for _, permit := range request.Permits {
		if err := permit.Validate(); err != nil {
			return err
		}
		key := string(permit.Scope) + ":" + permit.ScopeID
		if _, exists := seen[key]; exists {
			return fmt.Errorf("remote permit request contains duplicate scope %q", key)
		}
		seen[key] = struct{}{}
	}
	return nil
}

func (request PermitRequest) CanonicalPermits() []RemotePermit {
	permits := append([]RemotePermit(nil), request.Permits...)
	sort.Slice(permits, func(left, right int) bool {
		leftKey := string(permits[left].Scope) + ":" + permits[left].ScopeID
		rightKey := string(permits[right].Scope) + ":" + permits[right].ScopeID
		return strings.Compare(leftKey, rightKey) < 0
	})
	return permits
}

type PermitAcquisition struct {
	Acquired   bool
	NewlyAdded bool
	Blocked    *RemotePermit
}

// RemotePermitReleaser removes all dimensions for one immutable Attempt only
// after PostgreSQL proves the upstream operation no longer owns capacity.
type RemotePermitReleaser interface {
	ReleasePermits(context.Context, PermitRequest) error
}

// RemotePermitStore owns all dimensions for one immutable Attempt. Permits do
// not expire: only a durable terminal outcome or Reconciliation may release
// them.
type RemotePermitStore interface {
	RemotePermitReleaser
	AcquirePermits(context.Context, PermitRequest) (PermitAcquisition, error)
}
