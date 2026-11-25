package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

var exchangeMethodPattern = regexp.MustCompile(`^[A-Z]{1,16}$`)

type UsageHTTPExchangeRepository struct{ pool *pgxpool.Pool }

func NewUsageHTTPExchangeRepository(pool *pgxpool.Pool) (*UsageHTTPExchangeRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &UsageHTTPExchangeRepository{pool: pool}, nil
}

func (repository *UsageHTTPExchangeRepository) Record(ctx context.Context, exchange clienthttp.HTTPExchange) error {
	if repository == nil || repository.pool == nil {
		return fmt.Errorf("Usage HTTP exchange repository is not configured")
	}
	tenantID := exchange.TenantID
	if exchange.RequestBodyState == "" {
		exchange.RequestBodyState = "not_recorded"
	}
	if exchange.RequestHeaders == nil {
		exchange.RequestHeaders = map[string]string{}
	}
	if exchange.Headers == nil {
		exchange.Headers = map[string]string{}
	}
	if !canonicalULID(tenantID) {
		var err error
		tenantID, err = databaseID(tenantID, idPrefixTenant)
		if err != nil {
			return fmt.Errorf("Usage HTTP exchange Tenant ID is invalid: %w", err)
		}
	}
	if !canonicalULID(exchange.JobID) || !canonicalPrefixedULID(exchange.RequestID, "req_") ||
		!exchangeMethodPattern.MatchString(exchange.Method) || !strings.HasPrefix(exchange.Path, "/") || strings.ContainsAny(exchange.Path, "?#") || len(exchange.Path) > 2048 ||
		exchange.Status < 100 || exchange.Status > 599 || len(exchange.RequestContentType) > 128 || len(exchange.RequestBody) > 16384 || len(exchange.ContentType) > 128 || len(exchange.Body) > 16384 ||
		len(exchange.RequestHeaders) > 64 || !validRequestBodyState(exchange.RequestBodyState) || !validExchangeBodyState(exchange.BodyState) {
		return fmt.Errorf("Usage HTTP exchange is invalid")
	}
	requestHeaders, err := json.Marshal(exchange.RequestHeaders)
	if err != nil {
		return fmt.Errorf("encode Usage HTTP request headers: %w", err)
	}
	responseHeaders, err := json.Marshal(exchange.Headers)
	if err != nil {
		return fmt.Errorf("encode Usage HTTP response headers: %w", err)
	}
	createdAt := exchange.CreatedAt.UTC()
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	result, err := repository.pool.Exec(ctx, `
		INSERT INTO operator_usage_http_exchanges (
		    tenant_id, job_id, request_id, method, path,
		    request_content_type, request_headers, request_body, request_body_state,
		    response_status,
		    response_content_type, response_headers, response_body, response_body_state, created_at
		)
		SELECT $1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9, $10, $11, $12::jsonb, $13, $14, $15
		FROM jobs WHERE tenant_id = $1 AND id = $2
		ON CONFLICT (tenant_id, request_id) DO NOTHING`,
		tenantID, exchange.JobID, exchange.RequestID, exchange.Method, exchange.Path,
		exchange.RequestContentType, requestHeaders, exchange.RequestBody, exchange.RequestBodyState,
		exchange.Status, exchange.ContentType, responseHeaders, exchange.Body, exchange.BodyState, createdAt)
	if err != nil {
		return fmt.Errorf("insert Usage HTTP exchange: %w", err)
	}
	if result.RowsAffected() == 0 {
		return nil
	}
	_, err = repository.pool.Exec(ctx, `
		DELETE FROM operator_usage_http_exchanges
		WHERE tenant_id = $1 AND job_id = $2 AND request_id IN (
		    SELECT request_id FROM operator_usage_http_exchanges
		    WHERE tenant_id = $1 AND job_id = $2
		    ORDER BY created_at DESC, request_id DESC OFFSET 100
		)`, tenantID, exchange.JobID)
	if err != nil {
		return fmt.Errorf("bound Usage HTTP exchanges per Job: %w", err)
	}
	return nil
}

func canonicalPrefixedULID(value, prefix string) bool {
	raw, ok := strings.CutPrefix(value, prefix)
	return ok && canonicalULID(raw)
}

func canonicalULID(value string) bool {
	if len(value) != 26 {
		return false
	}
	parsed, err := ulid.ParseStrict(value)
	return err == nil && parsed.String() == value
}

func validExchangeBodyState(value string) bool {
	switch value {
	case "complete", "empty", "too_large", "invalid_json", "non_json", "interrupted":
		return true
	default:
		return false
	}
}

func validRequestBodyState(value string) bool {
	return value == "not_recorded" || validExchangeBodyState(value)
}
