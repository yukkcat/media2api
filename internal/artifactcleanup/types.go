// Package artifactcleanup owns the durable garbage-collection loop for media
// objects. PostgreSQL remains authoritative; object-store listings are only
// advisory discovery input.
package artifactcleanup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

const (
	ObjectKindArtifact  = "ARTIFACT"
	ObjectKindStaging   = "STAGING"
	ObjectKindMultipart = "MULTIPART"

	TaskStatusPending      = "PENDING"
	TaskStatusDeleting     = "DELETING"
	TaskStatusDeleteFailed = "DELETE_FAILED"
	TaskStatusDeleted      = "DELETED"
)

var (
	// ErrLeaseLost means another cleanup worker owns the task now. Callers must
	// treat the operation as non-authoritative and never overwrite its state.
	ErrLeaseLost = errors.New("artifact cleanup lease was lost")
	// ErrNotEligible means a durable reference or retention condition changed
	// after discovery. The task should be deferred and tried again later.
	ErrNotEligible = errors.New("artifact cleanup candidate is no longer eligible")
)

// Candidate is a discovery result. ObservedAt is set for object-store
// listings and is intentionally optional for database-derived candidates.
type Candidate struct {
	TenantID   string
	Store      string
	ObjectKey  string
	ObjectKind string
	UploadID   string
	ArtifactID string
	Reason     string
	ObservedAt time.Time
}

func (candidate Candidate) Validate() error {
	if strings.TrimSpace(candidate.TenantID) == "" || strings.TrimSpace(candidate.Store) == "" {
		return fmt.Errorf("cleanup candidate tenant and store are required")
	}
	if strings.TrimSpace(candidate.ObjectKey) == "" || strings.ContainsAny(candidate.ObjectKey, "\\\x00") ||
		strings.HasPrefix(candidate.ObjectKey, "/") || strings.Contains(candidate.ObjectKey, ":") {
		return fmt.Errorf("cleanup candidate object key is invalid")
	}
	if strings.TrimSpace(candidate.Reason) == "" || len(candidate.Reason) > 128 || strings.TrimSpace(candidate.Reason) != candidate.Reason {
		return fmt.Errorf("cleanup candidate reason must contain between 1 and 128 trimmed bytes")
	}
	switch candidate.ObjectKind {
	case ObjectKindArtifact:
		if strings.TrimSpace(candidate.ArtifactID) == "" || strings.TrimSpace(candidate.UploadID) != "" {
			return fmt.Errorf("Artifact cleanup candidate identity is invalid")
		}
	case ObjectKindStaging:
		if strings.TrimSpace(candidate.ArtifactID) != "" || strings.TrimSpace(candidate.UploadID) != "" {
			return fmt.Errorf("staging cleanup candidate identity is invalid")
		}
	case ObjectKindMultipart:
		if strings.TrimSpace(candidate.UploadID) == "" || len(candidate.UploadID) > 1024 ||
			strings.ContainsAny(candidate.UploadID, "\x00\r\n") || strings.TrimSpace(candidate.ArtifactID) != "" {
			return fmt.Errorf("multipart cleanup candidate identity is invalid")
		}
	default:
		return fmt.Errorf("cleanup candidate object kind %q is invalid", candidate.ObjectKind)
	}
	return nil
}

// Task is the durable cleanup task snapshot returned by a claim.
type Task struct {
	ID               string
	TenantID         string
	Store            string
	ObjectKey        string
	ObjectKind       string
	UploadID         string
	ArtifactID       string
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
	DeletedAt        time.Time
}

func (task Task) Validate() error {
	if raw, err := ulid.ParseStrict(task.ID); err != nil || raw.String() != task.ID {
		return fmt.Errorf("cleanup task ID must be a canonical ULID")
	}
	if err := (Candidate{
		TenantID: task.TenantID, Store: task.Store, ObjectKey: task.ObjectKey,
		ObjectKind: task.ObjectKind, UploadID: task.UploadID, ArtifactID: task.ArtifactID,
		Reason: task.Reason,
	}).Validate(); err != nil {
		return err
	}
	switch task.Status {
	case TaskStatusPending, TaskStatusDeleteFailed:
		if task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() {
			return fmt.Errorf("non-deleting cleanup task cannot have a lease")
		}
	case TaskStatusDeleting:
		if err := validateOwner(task.LeaseOwner); err != nil || task.LeaseExpiresAt.IsZero() {
			return fmt.Errorf("deleting cleanup task lease is invalid")
		}
	case TaskStatusDeleted:
		if task.LeaseOwner != "" || !task.LeaseExpiresAt.IsZero() || task.DeletedAt.IsZero() {
			return fmt.Errorf("deleted cleanup task state is invalid")
		}
	default:
		return fmt.Errorf("cleanup task status %q is invalid", task.Status)
	}
	if task.AttemptCount < 0 || task.NextAttemptAt.IsZero() || task.CreatedAt.IsZero() || task.UpdatedAt.IsZero() || task.UpdatedAt.Before(task.CreatedAt) || task.NextAttemptAt.Before(task.CreatedAt) {
		return fmt.Errorf("cleanup task timestamps or attempt count are invalid")
	}
	if task.Status == TaskStatusDeleteFailed {
		if task.LastErrorCode == "" || len(task.LastErrorCode) > 128 || strings.TrimSpace(task.LastErrorCode) != task.LastErrorCode {
			return fmt.Errorf("failed cleanup task error code is invalid")
		}
	} else if task.LastErrorCode != "" || task.LastErrorMessage != "" {
		return fmt.Errorf("non-failed cleanup task cannot have an error")
	}
	if !task.DeletedAt.IsZero() && task.DeletedAt.Before(task.CreatedAt) {
		return fmt.Errorf("cleanup task deletion time is invalid")
	}
	return nil
}

type DiscoverRequest struct {
	EligibleBefore time.Time
	Limit          int
}

func (request DiscoverRequest) Validate() error {
	if request.EligibleBefore.IsZero() {
		return fmt.Errorf("cleanup discovery cutoff is required")
	}
	if request.Limit < 1 || request.Limit > 1000 {
		return fmt.Errorf("cleanup discovery limit must be between 1 and 1000")
	}
	return nil
}

type ClaimRequest struct {
	Owner     string
	Store     string
	BatchSize int
	Lease     time.Duration
}

func (request ClaimRequest) Validate() error {
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if strings.TrimSpace(request.Store) == "" || len(request.Store) > 128 || strings.TrimSpace(request.Store) != request.Store {
		return fmt.Errorf("cleanup store must contain between 1 and 128 trimmed bytes")
	}
	if request.BatchSize < 1 || request.BatchSize > 1000 {
		return fmt.Errorf("cleanup batch size must be between 1 and 1000")
	}
	if request.Lease < time.Millisecond {
		return fmt.Errorf("cleanup lease must be at least one millisecond")
	}
	return nil
}

type RetryRequest struct {
	ID           string
	Owner        string
	ErrorCode    string
	ErrorMessage string
	RetryAfter   time.Duration
}

func (request RetryRequest) Validate() error {
	if raw, err := ulid.ParseStrict(request.ID); err != nil || raw.String() != request.ID {
		return fmt.Errorf("cleanup task ID must be a canonical ULID")
	}
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if request.ErrorCode == "" || len(request.ErrorCode) > 128 || strings.TrimSpace(request.ErrorCode) != request.ErrorCode {
		return fmt.Errorf("cleanup error code must contain between 1 and 128 trimmed bytes")
	}
	if request.RetryAfter < time.Millisecond {
		return fmt.Errorf("cleanup retry timing is invalid")
	}
	return nil
}

// DeferRequest returns a leased task to the pending queue without recording a
// deletion failure. It is used when a durable reference becomes active again
// between discovery and the destructive object-store operation.
type DeferRequest struct {
	ID         string
	Owner      string
	RetryAfter time.Duration
}

func (request DeferRequest) Validate() error {
	if raw, err := ulid.ParseStrict(request.ID); err != nil || raw.String() != request.ID {
		return fmt.Errorf("cleanup task ID must be a canonical ULID")
	}
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if request.RetryAfter < time.Millisecond {
		return fmt.Errorf("cleanup defer timing is invalid")
	}
	return nil
}

type Repository interface {
	Discover(context.Context, DiscoverRequest) ([]Candidate, error)
	Enqueue(context.Context, []Task) error
	Claim(context.Context, ClaimRequest) ([]Task, error)
	Prepare(context.Context, Task) error
	Complete(context.Context, Task) error
	Defer(context.Context, DeferRequest) error
	Retry(context.Context, RetryRequest) error
}

type Stats struct {
	Discovered int
	Enqueued   int
	Claimed    int
	Completed  int
	Retried    int
}

func validateOwner(owner string) error {
	if owner == "" || len(owner) > 128 || strings.TrimSpace(owner) != owner {
		return fmt.Errorf("cleanup owner must contain between 1 and 128 trimmed bytes")
	}
	return nil
}
