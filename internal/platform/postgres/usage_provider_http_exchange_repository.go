package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/httpcapture"
	"github.com/yukkcat/media2api/internal/provider"
)

var providerExchangeMethodPattern = regexp.MustCompile("^[A-Z]{1,16}$")

type UsageProviderHTTPExchangeRepository struct{ pool *pgxpool.Pool }

func NewUsageProviderHTTPExchangeRepository(pool *pgxpool.Pool) (*UsageProviderHTTPExchangeRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &UsageProviderHTTPExchangeRepository{pool: pool}, nil
}

func (repository *UsageProviderHTTPExchangeRepository) RecordProviderHTTPExchange(ctx context.Context, exchange provider.ProviderHTTPExchange) error {
	if repository == nil || repository.pool == nil {
		return fmt.Errorf("Usage Provider HTTP exchange repository is not configured")
	}
	if !canonicalULID(exchange.TenantID) || !canonicalULID(exchange.JobID) || !canonicalULID(exchange.AttemptID) ||
		!canonicalPrefixedULID(exchange.RequestID, "req_") ||
		!providerExchangeMethodPattern.MatchString(exchange.Method) ||
		!strings.HasPrefix(exchange.Path, "/") || strings.ContainsAny(exchange.Path, "?#") || len(exchange.Path) > 2048 ||
		len(exchange.RequestContentType) > 128 || len(exchange.RequestBody) > httpcapture.MaxJSONBytes ||
		len(exchange.ResponseContentType) > 128 || len(exchange.ResponseBody) > httpcapture.MaxJSONBytes ||
		!validProviderRequestBodyState(exchange.RequestBodyState) || !validExchangeBodyState(exchange.ResponseBodyState) ||
		exchange.ResponseStatus != nil && (*exchange.ResponseStatus < 100 || *exchange.ResponseStatus > 599) {
		return fmt.Errorf("Usage Provider HTTP exchange is invalid")
	}
	if exchange.CreatedAt.IsZero() {
		return fmt.Errorf("Usage Provider HTTP exchange timestamp is required")
	}
	requestHeaders, err := json.Marshal(exchange.RequestHeaders)
	if err != nil {
		return fmt.Errorf("encode Usage Provider HTTP request headers: %w", err)
	}
	responseHeaders, err := json.Marshal(exchange.ResponseHeaders)
	if err != nil {
		return fmt.Errorf("encode Usage Provider HTTP response headers: %w", err)
	}
	result, err := repository.pool.Exec(ctx, `
		INSERT INTO operator_usage_provider_http_exchanges (
		    tenant_id, job_id, attempt_id, request_id, operation, method, path,
		    request_content_type, request_headers, request_body, request_body_state,
		    response_status, response_content_type, response_headers, response_body, response_body_state, created_at
		)
		SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13, $14::jsonb, $15, $16, $17
		FROM attempts WHERE tenant_id = $1 AND job_id = $2 AND id = $3
		ON CONFLICT (tenant_id, request_id) DO NOTHING`,
		exchange.TenantID, exchange.JobID, exchange.AttemptID, exchange.RequestID, exchange.Operation,
		exchange.Method, exchange.Path, exchange.RequestContentType, requestHeaders, exchange.RequestBody,
		exchange.RequestBodyState, exchange.ResponseStatus, exchange.ResponseContentType, responseHeaders,
		exchange.ResponseBody, exchange.ResponseBodyState, exchange.CreatedAt.UTC())
	if err != nil {
		return fmt.Errorf("insert Usage Provider HTTP exchange: %w", err)
	}
	if result.RowsAffected() == 0 {
		return nil
	}
	_, err = repository.pool.Exec(ctx, `
		DELETE FROM operator_usage_provider_http_exchanges
		WHERE tenant_id = $1 AND job_id = $2 AND request_id IN (
		    SELECT request_id FROM operator_usage_provider_http_exchanges
		    WHERE tenant_id = $1 AND job_id = $2
		    ORDER BY created_at DESC, request_id DESC OFFSET 100
		)`, exchange.TenantID, exchange.JobID)
	if err != nil {
		return fmt.Errorf("bound Usage Provider HTTP exchanges per Job: %w", err)
	}
	return nil
}

func validProviderRequestBodyState(value string) bool {
	switch value {
	case "complete", "empty", "too_large", "invalid_json", "non_json", "interrupted":
		return true
	default:
		return false
	}
}
