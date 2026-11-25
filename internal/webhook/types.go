// Package webhook owns durable, signed delivery of terminal Job events.
//
// Webhook delivery is deliberately separate from request handling and from
// the provider worker. A delivery is an at-least-once side effect backed by a
// PostgreSQL lease, so a process crash can never make a terminal Job lose its
// callback permanently.
package webhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

const (
	StatusPending    = "PENDING"
	StatusDelivering = "DELIVERING"
	StatusDelivered  = "DELIVERED"
	StatusRetryWait  = "RETRY_WAIT"
	StatusDeadLetter = "DEAD_LETTER"

	EventJobSucceeded = "JOB_SUCCEEDED"
	EventJobFailed    = "JOB_FAILED"
	EventJobCanceled  = "JOB_CANCELED"

	maxOwnerBytes        = 128
	maxDeliveryIDBytes   = 256
	maxTargetURLBytes    = 2048
	maxSecretRefBytes    = 128
	maxErrorCodeBytes    = 64
	maxErrorMessageBytes = 2048
)

var (
	ErrLeaseLost         = errors.New("webhook delivery lease was lost")
	ErrNotFound          = errors.New("webhook delivery was not found")
	ErrNotEligible       = errors.New("webhook delivery is not eligible for this operation")
	ErrSecretUnavailable = errors.New("webhook signing secret is unavailable")
	ErrTargetRejected    = errors.New("webhook target was rejected")

	webhookErrorCodePattern = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)
	secretRefPattern        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// Delivery is the durable state-machine snapshot returned by a claim.
// Delivery IDs are deterministic event identities and therefore are not
// required to be ULIDs. Tenant and Job IDs are database-form canonical ULIDs.
type Delivery struct {
	ID               string
	TenantID         string
	JobID            string
	EventType        string
	TargetURL        string
	SecretRef        string
	Payload          []byte
	Status           string
	AttemptCount     int
	NextAttemptAt    time.Time
	LeaseOwner       string
	LeaseExpiresAt   time.Time
	LastErrorCode    string
	LastErrorMessage string
	LastHTTPStatus   int
	DeliveredAt      time.Time
	DeadLetteredAt   time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (delivery Delivery) Validate() error {
	if delivery.ID == "" || len(delivery.ID) > maxDeliveryIDBytes || strings.TrimSpace(delivery.ID) != delivery.ID || strings.ContainsAny(delivery.ID, "\x00\r\n") {
		return fmt.Errorf("webhook delivery ID must contain between 1 and %d safe bytes", maxDeliveryIDBytes)
	}
	if err := ValidateRawULID("webhook Tenant ID", delivery.TenantID); err != nil {
		return err
	}
	if err := ValidateRawULID("webhook Job ID", delivery.JobID); err != nil {
		return err
	}
	if !validEventType(delivery.EventType) {
		return fmt.Errorf("webhook event type %q is invalid", delivery.EventType)
	}
	if delivery.TargetURL == "" || len(delivery.TargetURL) > maxTargetURLBytes || strings.TrimSpace(delivery.TargetURL) != delivery.TargetURL || strings.ContainsAny(delivery.TargetURL, "\x00\r\n") {
		return fmt.Errorf("webhook target URL is invalid")
	}
	if delivery.SecretRef != "" && (len(delivery.SecretRef) > maxSecretRefBytes || strings.TrimSpace(delivery.SecretRef) != delivery.SecretRef || strings.ContainsAny(delivery.SecretRef, "\x00\r\n")) {
		return fmt.Errorf("webhook secret reference is invalid")
	}
	if len(delivery.Payload) == 0 || !json.Valid(delivery.Payload) || !isJSONObject(delivery.Payload) {
		return fmt.Errorf("webhook payload must be a JSON object")
	}
	if delivery.AttemptCount < 0 {
		return fmt.Errorf("webhook attempt count cannot be negative")
	}
	if !validHTTPStatus(delivery.LastHTTPStatus) {
		return fmt.Errorf("webhook last HTTP status is invalid")
	}
	if delivery.LastErrorCode != "" && !webhookErrorCodePattern.MatchString(delivery.LastErrorCode) {
		return fmt.Errorf("webhook last error code is invalid")
	}
	if len(delivery.LastErrorMessage) > maxErrorMessageBytes {
		return fmt.Errorf("webhook last error message exceeds %d bytes", maxErrorMessageBytes)
	}
	if delivery.NextAttemptAt.IsZero() || delivery.CreatedAt.IsZero() || delivery.UpdatedAt.IsZero() {
		return fmt.Errorf("webhook delivery timestamps are required")
	}
	if delivery.UpdatedAt.Before(delivery.CreatedAt) || delivery.NextAttemptAt.Before(delivery.CreatedAt) {
		return fmt.Errorf("webhook delivery timestamp order is invalid")
	}
	if !delivery.DeliveredAt.IsZero() && delivery.DeliveredAt.Before(delivery.CreatedAt) {
		return fmt.Errorf("webhook delivered timestamp is invalid")
	}
	if !delivery.DeadLetteredAt.IsZero() && delivery.DeadLetteredAt.Before(delivery.CreatedAt) {
		return fmt.Errorf("webhook dead-letter timestamp is invalid")
	}

	switch delivery.Status {
	case StatusPending, StatusRetryWait:
		if delivery.LeaseOwner != "" || !delivery.LeaseExpiresAt.IsZero() || !delivery.DeliveredAt.IsZero() || !delivery.DeadLetteredAt.IsZero() {
			return fmt.Errorf("pending webhook delivery has incompatible state")
		}
	case StatusDelivering:
		if err := ValidateOwner(delivery.LeaseOwner); err != nil || delivery.LeaseExpiresAt.IsZero() || !delivery.DeliveredAt.IsZero() || !delivery.DeadLetteredAt.IsZero() {
			return fmt.Errorf("delivering webhook delivery lease is invalid")
		}
	case StatusDelivered:
		if delivery.LeaseOwner != "" || !delivery.LeaseExpiresAt.IsZero() || delivery.DeliveredAt.IsZero() || !delivery.DeadLetteredAt.IsZero() {
			return fmt.Errorf("delivered webhook delivery has incompatible state")
		}
	case StatusDeadLetter:
		if delivery.LeaseOwner != "" || !delivery.LeaseExpiresAt.IsZero() || delivery.DeadLetteredAt.IsZero() || !delivery.DeliveredAt.IsZero() {
			return fmt.Errorf("dead-letter webhook delivery has incompatible state")
		}
	default:
		return fmt.Errorf("webhook delivery status %q is invalid", delivery.Status)
	}
	return nil
}

type ClaimRequest struct {
	Owner       string
	BatchSize   int
	Lease       time.Duration
	MaxAttempts int
}

func (request ClaimRequest) Validate() error {
	if err := ValidateOwner(request.Owner); err != nil {
		return err
	}
	if request.BatchSize < 1 || request.BatchSize > 1000 {
		return fmt.Errorf("webhook batch size must be between 1 and 1000")
	}
	if request.Lease < time.Millisecond {
		return fmt.Errorf("webhook lease must be at least one millisecond")
	}
	if request.MaxAttempts < 1 || request.MaxAttempts > math.MaxInt32 {
		return fmt.Errorf("webhook maximum attempts is invalid")
	}
	return nil
}

type CompleteRequest struct {
	TenantID   string
	ID         string
	Owner      string
	HTTPStatus int
}

func (request CompleteRequest) Validate() error {
	if err := ValidateRawULID("webhook Tenant ID", request.TenantID); err != nil {
		return err
	}
	if err := validateDeliveryID(request.ID); err != nil {
		return err
	}
	if err := ValidateOwner(request.Owner); err != nil {
		return err
	}
	if request.HTTPStatus < 200 || request.HTTPStatus > 299 {
		return fmt.Errorf("webhook completion HTTP status must be between 200 and 299")
	}
	return nil
}

type RetryRequest struct {
	TenantID     string
	ID           string
	Owner        string
	ErrorCode    string
	ErrorMessage string
	RetryAfter   time.Duration
	HTTPStatus   int
}

func (request RetryRequest) Validate() error {
	if err := ValidateRawULID("webhook Tenant ID", request.TenantID); err != nil {
		return err
	}
	if err := validateDeliveryID(request.ID); err != nil {
		return err
	}
	if err := ValidateOwner(request.Owner); err != nil {
		return err
	}
	if !webhookErrorCodePattern.MatchString(request.ErrorCode) {
		return fmt.Errorf("webhook error code is invalid")
	}
	if len(request.ErrorMessage) > maxErrorMessageBytes {
		return fmt.Errorf("webhook error message exceeds %d bytes", maxErrorMessageBytes)
	}
	if request.RetryAfter < time.Millisecond {
		return fmt.Errorf("webhook retry delay must be at least one millisecond")
	}
	if request.HTTPStatus != 0 && !validHTTPStatus(request.HTTPStatus) {
		return fmt.Errorf("webhook retry HTTP status is invalid")
	}
	return nil
}

type DeadLetterRequest struct {
	TenantID     string
	ID           string
	Owner        string
	ErrorCode    string
	ErrorMessage string
	HTTPStatus   int
}

func (request DeadLetterRequest) Validate() error {
	if err := ValidateRawULID("webhook Tenant ID", request.TenantID); err != nil {
		return err
	}
	if err := validateDeliveryID(request.ID); err != nil {
		return err
	}
	if err := ValidateOwner(request.Owner); err != nil {
		return err
	}
	if !webhookErrorCodePattern.MatchString(request.ErrorCode) {
		return fmt.Errorf("webhook error code is invalid")
	}
	if len(request.ErrorMessage) > maxErrorMessageBytes {
		return fmt.Errorf("webhook error message exceeds %d bytes", maxErrorMessageBytes)
	}
	if request.HTTPStatus != 0 && !validHTTPStatus(request.HTTPStatus) {
		return fmt.Errorf("webhook dead-letter HTTP status is invalid")
	}
	return nil
}

type ReplayRequest struct {
	TenantID string
	ID       string
}

func (request ReplayRequest) Validate() error {
	if err := ValidateRawULID("webhook Tenant ID", request.TenantID); err != nil {
		return err
	}
	return validateDeliveryID(request.ID)
}

type GetRequest struct {
	TenantID string
	ID       string
}

func (request GetRequest) Validate() error {
	if err := ValidateRawULID("webhook Tenant ID", request.TenantID); err != nil {
		return err
	}
	return validateDeliveryID(request.ID)
}

type Stats struct {
	Claimed      int
	Delivered    int
	Retried      int
	DeadLettered int
}

// Repository is the durable Webhook delivery boundary. Every state-changing
// method uses the claimed owner as a compare-and-swap fence.
type Repository interface {
	DeadLetterExhausted(context.Context, int) (int, error)
	Claim(context.Context, ClaimRequest) ([]Delivery, error)
	MarkDelivered(context.Context, CompleteRequest) error
	Retry(context.Context, RetryRequest) error
	DeadLetter(context.Context, DeadLetterRequest) error
	Replay(context.Context, ReplayRequest) error
	Get(context.Context, GetRequest) (Delivery, error)
}

// SecretResolver retrieves a signing secret without exposing it to the
// durable Job or WebhookDelivery rows.
type SecretResolver interface {
	Resolve(context.Context, string) ([]byte, error)
}

// Sender performs one HTTP attempt. The module owns retries and durable state;
// the sender only performs the bounded network operation and returns the HTTP
// status plus a bounded diagnostic body.
type Sender interface {
	Send(context.Context, Delivery, []byte) (SendResult, error)
}

type SendResult struct {
	HTTPStatus       int
	ResponseBody     string
	ResponseTooLarge bool
}

func ValidateOwner(owner string) error {
	if owner == "" || len(owner) > maxOwnerBytes || strings.TrimSpace(owner) != owner || strings.ContainsAny(owner, "\x00\r\n") {
		return fmt.Errorf("webhook owner must contain between 1 and %d safe trimmed bytes", maxOwnerBytes)
	}
	return nil
}

func ValidateRawULID(name, value string) error {
	raw, err := ulid.ParseStrict(value)
	if err != nil || raw.String() != value {
		return fmt.Errorf("%s must be a canonical ULID", name)
	}
	return nil
}

func SecretRefValid(value string) bool {
	return secretRefPattern.MatchString(value)
}

func validateDeliveryID(value string) error {
	if value == "" || len(value) > maxDeliveryIDBytes || strings.TrimSpace(value) != value || strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("webhook delivery ID is invalid")
	}
	return nil
}

func validEventType(value string) bool {
	switch value {
	case EventJobSucceeded, EventJobFailed, EventJobCanceled:
		return true
	default:
		return false
	}
}

func validHTTPStatus(value int) bool {
	return value == 0 || value >= 100 && value <= 599
}

func isJSONObject(payload []byte) bool {
	trimmed := bytes.TrimSpace(payload)
	return len(trimmed) >= 2 && trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
}
