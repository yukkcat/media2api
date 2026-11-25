package postgres

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/webhook"
)

// WebhookDeliveryRepository is the PostgreSQL system-of-record adapter for
// terminal event callbacks. Claim and state transitions are intentionally
// single SQL statements so concurrent Webhook roles never serialize on an
// application-level lock.
type WebhookDeliveryRepository struct {
	queries *postgresdb.Queries
}

func NewWebhookDeliveryRepository(pool *pgxpool.Pool) (*WebhookDeliveryRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &WebhookDeliveryRepository{queries: postgresdb.New(pool)}, nil
}

func (repository *WebhookDeliveryRepository) DeadLetterExhausted(ctx context.Context, maxAttempts int) (int, error) {
	if maxAttempts < 1 || maxAttempts > math.MaxInt32 {
		return 0, fmt.Errorf("webhook maximum attempts is invalid")
	}
	rows, err := repository.queries.DeadLetterExhaustedWebhookDeliveries(ctx, postgresdb.DeadLetterExhaustedWebhookDeliveriesParams{
		MaxAttempts: int32(maxAttempts),
	})
	if err != nil {
		return 0, translateWebhookDatabaseError("dead-letter exhausted Webhook deliveries", err)
	}
	return int(rows), nil
}

func (repository *WebhookDeliveryRepository) Claim(ctx context.Context, request webhook.ClaimRequest) ([]webhook.Delivery, error) {
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("invalid Webhook claim request: %w", err)
	}
	owner := request.Owner
	rows, err := repository.queries.ClaimWebhookDeliveries(ctx, postgresdb.ClaimWebhookDeliveriesParams{
		MaxAttempts:       int32(request.MaxAttempts),
		BatchSize:         int32(request.BatchSize),
		LeaseOwner:        &owner,
		LeaseMilliseconds: request.Lease.Milliseconds(),
	})
	if err != nil {
		return nil, translateWebhookDatabaseError("claim Webhook deliveries", err)
	}
	deliveries := make([]webhook.Delivery, len(rows))
	for index, row := range rows {
		delivery, decodeErr := decodeWebhookDeliveryClaim(row)
		if decodeErr != nil {
			return nil, fmt.Errorf("decode claimed Webhook delivery %d: %w", index, decodeErr)
		}
		if delivery.Status != webhook.StatusDelivering || delivery.LeaseOwner != request.Owner || delivery.LeaseExpiresAt.IsZero() {
			return nil, fmt.Errorf("claimed Webhook delivery %s has an invalid lease", delivery.ID)
		}
		deliveries[index] = delivery
	}
	return deliveries, nil
}

func (repository *WebhookDeliveryRepository) MarkDelivered(ctx context.Context, request webhook.CompleteRequest) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Webhook completion request: %w", err)
	}
	owner := request.Owner
	status := int32(request.HTTPStatus)
	affected, err := repository.queries.MarkWebhookDelivered(ctx, postgresdb.MarkWebhookDeliveredParams{
		HttpStatus: &status,
		TenantID:   request.TenantID,
		ID:         request.ID,
		LeaseOwner: &owner,
	})
	if err != nil {
		return translateWebhookDatabaseError("mark Webhook delivery delivered", err)
	}
	if affected != 1 {
		return webhook.ErrLeaseLost
	}
	return nil
}

func (repository *WebhookDeliveryRepository) Retry(ctx context.Context, request webhook.RetryRequest) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Webhook retry request: %w", err)
	}
	owner := request.Owner
	code := request.ErrorCode
	message := request.ErrorMessage
	var status *int32
	if request.HTTPStatus != 0 {
		value := int32(request.HTTPStatus)
		status = &value
	}
	affected, err := repository.queries.RetryWebhookDelivery(ctx, postgresdb.RetryWebhookDeliveryParams{
		RetryMilliseconds: request.RetryAfter.Milliseconds(),
		ErrorCode:         &code,
		ErrorMessage:      &message,
		HttpStatus:        status,
		TenantID:          request.TenantID,
		ID:                request.ID,
		LeaseOwner:        &owner,
	})
	if err != nil {
		return translateWebhookDatabaseError("schedule Webhook delivery retry", err)
	}
	if affected != 1 {
		return webhook.ErrLeaseLost
	}
	return nil
}

func (repository *WebhookDeliveryRepository) DeadLetter(ctx context.Context, request webhook.DeadLetterRequest) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Webhook dead-letter request: %w", err)
	}
	owner := request.Owner
	code := request.ErrorCode
	message := request.ErrorMessage
	var status *int32
	if request.HTTPStatus != 0 {
		value := int32(request.HTTPStatus)
		status = &value
	}
	affected, err := repository.queries.DeadLetterWebhookDelivery(ctx, postgresdb.DeadLetterWebhookDeliveryParams{
		ErrorCode:    &code,
		ErrorMessage: &message,
		HttpStatus:   status,
		TenantID:     request.TenantID,
		ID:           request.ID,
		LeaseOwner:   &owner,
	})
	if err != nil {
		return translateWebhookDatabaseError("dead-letter Webhook delivery", err)
	}
	if affected != 1 {
		return webhook.ErrLeaseLost
	}
	return nil
}

func (repository *WebhookDeliveryRepository) Replay(ctx context.Context, request webhook.ReplayRequest) error {
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid Webhook replay request: %w", err)
	}
	affected, err := repository.queries.ReplayWebhookDelivery(ctx, postgresdb.ReplayWebhookDeliveryParams{
		TenantID: request.TenantID,
		ID:       request.ID,
	})
	if err != nil {
		return translateWebhookDatabaseError("replay Webhook delivery", err)
	}
	if affected != 1 {
		return webhook.ErrNotEligible
	}
	return nil
}

func (repository *WebhookDeliveryRepository) Get(ctx context.Context, request webhook.GetRequest) (webhook.Delivery, error) {
	if err := request.Validate(); err != nil {
		return webhook.Delivery{}, fmt.Errorf("invalid Webhook get request: %w", err)
	}
	row, err := repository.queries.GetWebhookDelivery(ctx, postgresdb.GetWebhookDeliveryParams{
		TenantID: request.TenantID,
		ID:       request.ID,
	})
	if err != nil {
		return webhook.Delivery{}, translateWebhookDatabaseError("get Webhook delivery", err)
	}
	delivery, err := decodeWebhookDelivery(row)
	if err != nil {
		return webhook.Delivery{}, fmt.Errorf("decode Webhook delivery: %w", err)
	}
	return delivery, nil
}

func decodeWebhookDelivery(row postgresdb.WebhookDelivery) (webhook.Delivery, error) {
	delivery := webhook.Delivery{
		ID:               row.ID,
		TenantID:         row.TenantID,
		JobID:            row.JobID,
		EventType:        row.EventType,
		TargetURL:        row.TargetUrl,
		SecretRef:        row.SecretRef,
		Payload:          append([]byte(nil), row.Payload...),
		Status:           row.Status,
		AttemptCount:     int(row.AttemptCount),
		NextAttemptAt:    optionalTimestamptz(row.NextAttemptAt),
		LeaseOwner:       stringPointerValue(row.LeaseOwner),
		LeaseExpiresAt:   optionalTimestamptz(row.LeaseExpiresAt),
		LastErrorCode:    stringPointerValue(row.LastErrorCode),
		LastErrorMessage: stringPointerValue(row.LastErrorMessage),
		LastHTTPStatus:   intPointerValue(row.LastHttpStatus),
		DeliveredAt:      optionalTimestamptz(row.DeliveredAt),
		DeadLetteredAt:   optionalTimestamptz(row.DeadLetteredAt),
		CreatedAt:        optionalTimestamptz(row.CreatedAt),
		UpdatedAt:        optionalTimestamptz(row.UpdatedAt),
	}
	if err := delivery.Validate(); err != nil {
		return webhook.Delivery{}, err
	}
	return delivery, nil
}

func decodeWebhookDeliveryClaim(row postgresdb.ClaimWebhookDeliveriesRow) (webhook.Delivery, error) {
	return decodeWebhookDelivery(postgresdb.WebhookDelivery(row))
}

func stringPointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func intPointerValue(value *int32) int {
	if value == nil {
		return 0
	}
	return int(*value)
}

func translateWebhookDatabaseError(operation string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("%s: %w", operation, webhook.ErrNotFound)
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ webhook.Repository = (*WebhookDeliveryRepository)(nil)
