package reconciliation

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/scheduling"
)

var ErrPermitReleaseLeaseLost = errors.New("remote permit release lease was lost")

type ClaimRequest struct {
	Owner     string
	Domain    string
	BatchSize int
	Lease     time.Duration
}

func (request ClaimRequest) Validate() error {
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if _, err := scheduling.ParseDomain(request.Domain); err != nil {
		return err
	}
	if request.BatchSize < 1 || request.BatchSize > 1000 {
		return fmt.Errorf("Reconciliation batch size must be between 1 and 1000")
	}
	if request.Lease < time.Millisecond {
		return fmt.Errorf("Reconciliation lease must be at least one millisecond")
	}
	return nil
}

type PermitReleaseClaim struct {
	TenantID   string
	JobID      string
	Owner      string
	Attempt    int
	LeaseUntil time.Time
	Permit     scheduling.PermitRequest
}

func (claim PermitReleaseClaim) Validate() error {
	if err := validateRawULID("Tenant ID", claim.TenantID); err != nil {
		return err
	}
	if err := validateRawULID("Job ID", claim.JobID); err != nil {
		return err
	}
	if err := validateOwner(claim.Owner); err != nil {
		return err
	}
	if claim.Attempt < 1 {
		return fmt.Errorf("remote permit release attempt must be positive")
	}
	if claim.LeaseUntil.IsZero() {
		return fmt.Errorf("remote permit release lease deadline is required")
	}
	if err := claim.Permit.Validate(); err != nil {
		return err
	}
	return nil
}

type RetryRequest struct {
	TenantID   string
	JobID      string
	AttemptID  string
	Owner      string
	ErrorCode  string
	RetryAfter time.Duration
}

func (request RetryRequest) Validate() error {
	if err := validateRawULID("Tenant ID", request.TenantID); err != nil {
		return err
	}
	if err := validateRawULID("Job ID", request.JobID); err != nil {
		return err
	}
	if err := validateRawULID("Attempt ID", request.AttemptID); err != nil {
		return err
	}
	if err := validateOwner(request.Owner); err != nil {
		return err
	}
	if request.ErrorCode == "" || len(request.ErrorCode) > 128 || strings.TrimSpace(request.ErrorCode) != request.ErrorCode {
		return fmt.Errorf("remote permit release error code must contain between 1 and 128 trimmed bytes")
	}
	if request.RetryAfter < time.Millisecond {
		return fmt.Errorf("remote permit release retry delay must be at least one millisecond")
	}
	return nil
}

type Repository interface {
	ClaimPermitReleases(context.Context, ClaimRequest) ([]PermitReleaseClaim, error)
	CompletePermitRelease(context.Context, PermitReleaseClaim) error
	RetryPermitRelease(context.Context, RetryRequest) error
}

type Stats struct {
	Claimed   int
	Completed int
	Retried   int
}

func validateOwner(owner string) error {
	if owner == "" || len(owner) > 128 || strings.TrimSpace(owner) != owner {
		return fmt.Errorf("Reconciliation owner must contain between 1 and 128 trimmed bytes")
	}
	return nil
}

func validateRawULID(name, value string) error {
	parsed, err := ulid.ParseStrict(value)
	if err != nil || parsed.String() != value {
		return fmt.Errorf("%s must be a canonical ULID", name)
	}
	return nil
}
