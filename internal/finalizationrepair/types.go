// Package finalizationrepair owns the durable recovery loop for Jobs that have
// reached FINALIZING but whose execution Outbox was not consumed. The package
// never talks to a provider; it only asks the durable repository to restore
// the normal FINALIZE Work Item path.
package finalizationrepair

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

const (
	TaskStatusPending        = "PENDING"
	TaskStatusRepairing      = "REPAIRING"
	TaskStatusRetryWait      = "RETRY_WAIT"
	TaskStatusCompleted      = "COMPLETED"
	TaskStatusReviewRequired = "REVIEW_REQUIRED"

	RepairOutcomeCompleted      = "COMPLETED"
	RepairOutcomeDeferred       = "DEFERRED"
	RepairOutcomeReviewRequired = "REVIEW_REQUIRED"
)

var (
	// ErrLeaseLost means another repair worker owns the task now. A caller must
	// never overwrite the task after receiving this error.
	ErrLeaseLost = errors.New("finalization repair lease was lost")
	// ErrDeferred means the current EXECUTE Outbox is actively leased by the
	// scheduler/worker and should be observed again later.
	ErrDeferred = errors.New("finalization repair is deferred")
)

// Candidate is a durable-state discovery result. It captures the exact Job
// version and terminal Attempt observed by the discovery query so a later
// repair can fail closed if either changes.
type Candidate struct {
	TenantID       string
	JobID          string
	AttemptID      string
	JobVersion     uint64
	AttemptVersion uint64
	Reason         string
}

func (candidate Candidate) Validate() error {
	for name, value := range map[string]string{
		"Tenant ID":  candidate.TenantID,
		"Job ID":     candidate.JobID,
		"Attempt ID": candidate.AttemptID,
	} {
		if raw, err := ulid.ParseStrict(value); err != nil || raw.String() != value {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if candidate.JobVersion < 1 || candidate.JobVersion > math.MaxInt64 {
		return fmt.Errorf("finalization repair Job version must be between 1 and %d", math.MaxInt64)
	}
	if candidate.AttemptVersion < 1 || candidate.AttemptVersion > math.MaxInt64 {
		return fmt.Errorf("finalization repair Attempt version must be between 1 and %d", math.MaxInt64)
	}
	if err := validateReason(candidate.Reason); err != nil {
		return err
	}
	return nil
}

// Task is the leased durable repair task returned by Claim.
type Task struct {
	ID               string
	TenantID         string
	JobID            string
	AttemptID        string
	JobVersion       uint64
	AttemptVersion   uint64
	Reason           string
	Status           string
	AttemptCount     int
	NextAttemptAt    time.Time
	LeaseOwner       string
	LeaseExpiresAt   time.Time
	LastErrorCode    string
	LastErrorMessage string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	CompletedAt      time.Time
}

func (task Task) Validate() error {
	if raw, err := ulid.ParseStrict(task.ID); err != nil || raw.String() != task.ID {
		return fmt.Errorf("finalization repair task ID must be a canonical ULID")
	}
	if err := (Candidate{
		TenantID: task.TenantID, JobID: task.JobID, AttemptID: task.AttemptID,
		JobVersion: task.JobVersion, AttemptVersion: task.AttemptVersion, Reason: task.Reason,
	}).Validate(); err != nil {
		return err
	}
	if task.AttemptCount < 0 || task.NextAttemptAt.IsZero() || task.CreatedAt.IsZero() ||
		task.UpdatedAt.IsZero() || task.UpdatedAt.Before(task.CreatedAt) ||
		task.NextAttemptAt.Before(task.CreatedAt) {
		return fmt.Errorf("finalization repair task timestamps or attempt count are invalid")
	}
	switch task.Status {
	case TaskStatusPending:
		if task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() || task.LastErrorCode != "" || task.LastErrorMessage != "" || !task.CompletedAt.IsZero() {
			return fmt.Errorf("pending finalization repair task has incompatible state")
		}
	case TaskStatusRepairing:
		if err := validateOwner(task.LeaseOwner); err != nil || task.LeaseExpiresAt.IsZero() || task.LastErrorCode != "" || task.LastErrorMessage != "" || !task.CompletedAt.IsZero() {
			return fmt.Errorf("repairing finalization repair task lease is invalid")
		}
	case TaskStatusRetryWait:
		if task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() || task.LastErrorCode == "" || !task.CompletedAt.IsZero() {
			return fmt.Errorf("retry-wait finalization repair task has incompatible state")
		}
	case TaskStatusCompleted:
		if task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() || task.LastErrorCode != "" || task.LastErrorMessage != "" || task.CompletedAt.IsZero() {
			return fmt.Errorf("completed finalization repair task has incompatible state")
		}
	case TaskStatusReviewRequired:
		if task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() || task.LastErrorCode == "" || !task.CompletedAt.IsZero() {
			return fmt.Errorf("review-required finalization repair task has incompatible state")
		}
	default:
		return fmt.Errorf("finalization repair task status %q is invalid", task.Status)
	}
	if !task.CompletedAt.IsZero() && task.CompletedAt.Before(task.CreatedAt) {
		return fmt.Errorf("finalization repair completion time is invalid")
	}
	return nil
}

type DiscoverRequest struct {
	EligibleBefore time.Time
	Limit          int
}

func (request DiscoverRequest) Validate() error {
	if request.EligibleBefore.IsZero() {
		return fmt.Errorf("finalization repair discovery cutoff is required")
	}
	if request.Limit < 1 || request.Limit > 1000 {
		return fmt.Errorf("finalization repair discovery limit must be between 1 and 1000")
	}
	return nil
}

type ClaimRequest struct {
	Owner     string
	BatchSize int
	Lease     time.Duration
}

func (request ClaimRequest) Validate() error {
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if request.BatchSize < 1 || request.BatchSize > 1000 {
		return fmt.Errorf("finalization repair batch size must be between 1 and 1000")
	}
	if request.Lease < time.Millisecond {
		return fmt.Errorf("finalization repair lease must be at least one millisecond")
	}
	return nil
}

// RepairRequest carries the exact claimed task and one fresh Outbox identity.
// The identity is used only when the current versioned EXECUTE Outbox is
// missing; an existing row is always reused.
type RepairRequest struct {
	Task     Task
	Owner    string
	OutboxID string
	Now      time.Time
}

func (request RepairRequest) Validate() error {
	if err := request.Task.Validate(); err != nil {
		return err
	}
	if request.Task.Status != TaskStatusRepairing {
		return fmt.Errorf("finalization repair requires a repairing task")
	}
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if request.Task.LeaseOwner != request.Owner || request.Task.LeaseExpiresAt.IsZero() {
		return fmt.Errorf("finalization repair task is not owned by the requested worker")
	}
	if raw, err := ulid.ParseStrict(request.OutboxID); err != nil || raw.String() != request.OutboxID {
		return fmt.Errorf("finalization repair Outbox ID must be a canonical ULID")
	}
	if request.Now.IsZero() {
		return fmt.Errorf("finalization repair time is required")
	}
	return nil
}

type RetryRequest struct {
	TaskID       string
	TenantID     string
	Owner        string
	ErrorCode    string
	ErrorMessage string
	RetryAfter   time.Duration
}

func (request RetryRequest) Validate() error {
	if raw, err := ulid.ParseStrict(request.TaskID); err != nil || raw.String() != request.TaskID {
		return fmt.Errorf("finalization repair task ID must be a canonical ULID")
	}
	if raw, err := ulid.ParseStrict(request.TenantID); err != nil || raw.String() != request.TenantID {
		return fmt.Errorf("finalization repair Tenant ID must be a canonical ULID")
	}
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if request.ErrorCode == "" || len(request.ErrorCode) > 128 || strings.TrimSpace(request.ErrorCode) != request.ErrorCode {
		return fmt.Errorf("finalization repair error code must contain between 1 and 128 trimmed bytes")
	}
	if len(request.ErrorMessage) > 2048 {
		return fmt.Errorf("finalization repair error message exceeds 2048 bytes")
	}
	if request.RetryAfter < time.Millisecond {
		return fmt.Errorf("finalization repair retry delay must be at least one millisecond")
	}
	return nil
}

type RepairOutcome string

func (outcome RepairOutcome) Valid() bool {
	return outcome == RepairOutcomeCompleted || outcome == RepairOutcomeDeferred || outcome == RepairOutcomeReviewRequired
}

type Stats struct {
	Discovered int
	Enqueued   int
	Claimed    int
	Completed  int
	Retried    int
	Reviewed   int
	Deferred   int
}

type Repository interface {
	Discover(context.Context, DiscoverRequest) ([]Candidate, error)
	Enqueue(context.Context, []Task) error
	Claim(context.Context, ClaimRequest) ([]Task, error)
	Repair(context.Context, RepairRequest) (RepairOutcome, error)
	Retry(context.Context, RetryRequest) error
}

func validateOwner(owner string) error {
	if owner == "" || len(owner) > 128 || strings.TrimSpace(owner) != owner {
		return fmt.Errorf("finalization repair owner must contain between 1 and 128 trimmed bytes")
	}
	return nil
}

func validateReason(reason string) error {
	if reason == "" || len(reason) > 128 || strings.TrimSpace(reason) != reason {
		return fmt.Errorf("finalization repair reason must contain between 1 and 128 trimmed bytes")
	}
	return nil
}
