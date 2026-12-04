package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *OperatorRepository) FindUsageArtifact(ctx context.Context, tenant, jobID, artifactID string) (controlplane.UsageArtifactObject, error) {
	if repository == nil || repository.pool == nil || tenant == "" || jobID == "" || artifactID == "" {
		return controlplane.UsageArtifactObject{}, controlplane.ErrUsageArtifactNotFound
	}
	var store, objectKey, mediaType string
	var sizeBytes int64
	var checksum []byte
	err := repository.pool.QueryRow(ctx, `
		SELECT store, object_key, media_type, size_bytes, checksum_sha256
		FROM artifacts
		WHERE tenant_id = $1 AND job_id = $2 AND id = $3 AND kind = 'OUTPUT'
		  AND content_status = 'AVAILABLE' AND retention_status = 'RETAINED'
		  AND (expires_at IS NULL OR expires_at > clock_timestamp())
		  AND media_type IS NOT NULL AND size_bytes IS NOT NULL AND checksum_sha256 IS NOT NULL`,
		tenant, jobID, artifactID).Scan(&store, &objectKey, &mediaType, &sizeBytes, &checksum)
	if errors.Is(err, pgx.ErrNoRows) {
		link, err := repository.queries.GetOperatorUsageExternalImage(ctx, postgresdb.GetOperatorUsageExternalImageParams{TenantID: tenant, JobID: jobID, ArtifactID: artifactID})
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.UsageArtifactObject{}, controlplane.ErrUsageArtifactNotFound
		}
		if err != nil {
			return controlplane.UsageArtifactObject{}, err
		}
		return controlplane.UsageArtifactObject{ExternalURL: link.Url, MediaType: link.MediaType}, nil
	}
	if err != nil {
		return controlplane.UsageArtifactObject{}, err
	}
	if artifact.ValidateObjectKey(objectKey) != nil || sizeBytes < 1 || len(checksum) != 32 ||
		strings.TrimSpace(mediaType) == "" {
		return controlplane.UsageArtifactObject{}, controlplane.ErrUsageArtifactNotFound
	}
	result := controlplane.UsageArtifactObject{Store: store, ObjectKey: objectKey, MediaType: mediaType, SizeBytes: sizeBytes}
	copy(result.ChecksumSHA256[:], checksum)
	return result, nil
}

func optionalUsageTimestamp(value *time.Time) pgtype.Timestamptz {
	if value == nil {
		return pgtype.Timestamptz{}
	}
	return timestamptz(*value)
}

func usageTimestamp(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	stamp := value.Time.UTC()
	return &stamp
}

func usageDimension(value *int32) *int {
	if value == nil {
		return nil
	}
	number := int(*value)
	return &number
}

func (repository *OperatorRepository) GetUsageLog(ctx context.Context, tenant, jobID string) (controlplane.UsageLogDetailRecord, error) {
	if repository == nil || repository.pool == nil || tenant == "" || jobID == "" {
		return controlplane.UsageLogDetailRecord{}, fmt.Errorf("usage detail repository and identity are required")
	}
	// A bounded read-only snapshot keeps the summary, attempts and output counts
	// consistent while a worker is committing a new terminal result.
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, err
	}
	// Best effort: a successful read commits below, so rollback then reports a closed transaction.
	defer func() { _ = tx.Rollback(ctx) }()
	reader := &OperatorRepository{pool: repository.pool, queries: repository.queries.WithTx(tx)}
	rows, err := reader.ListUsageLogs(ctx, controlplane.UsageLogQuery{ListQuery: controlplane.ListQuery{TenantID: tenant, Limit: 1}, JobID: jobID})
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, err
	}
	if len(rows) != 1 {
		return controlplane.UsageLogDetailRecord{}, controlplane.ErrUsageLogNotFound
	}
	prompt, err := reader.queries.GetOperatorUsagePrompt(ctx, postgresdb.GetOperatorUsagePromptParams{TenantID: tenant, JobID: jobID})
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, err
	}
	attempts, err := reader.queries.ListOperatorUsageAttempts(ctx, postgresdb.ListOperatorUsageAttemptsParams{TenantID: tenant, JobID: jobID})
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, err
	}
	artifacts, err := reader.queries.ListOperatorUsageArtifactsByJobs(ctx, postgresdb.ListOperatorUsageArtifactsByJobsParams{TenantID: tenant, JobIds: []string{jobID}, PerJobLimit: 101})
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, err
	}
	exchangeRows, err := tx.Query(ctx, `
		SELECT request_id, method, path, request_content_type, request_headers,
		       request_body, request_body_state, response_status, response_content_type,
		       response_headers, response_body, response_body_state, created_at
		FROM operator_usage_http_exchanges
		WHERE tenant_id = $1 AND job_id = $2
		ORDER BY created_at ASC, request_id ASC
		LIMIT 100`, tenant, jobID)
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, fmt.Errorf("list Operator Usage HTTP exchanges: %w", err)
	}
	exchanges := make([]controlplane.UsageHTTPExchange, 0, 8)
	for exchangeRows.Next() {
		var item controlplane.UsageHTTPExchange
		var requestHeaders, responseHeaders []byte
		var createdAt time.Time
		if err := exchangeRows.Scan(&item.RequestID, &item.Method, &item.Path, &item.RequestContentType, &requestHeaders, &item.RequestBody, &item.RequestBodyState, &item.Status, &item.ContentType, &responseHeaders, &item.Body, &item.BodyState, &createdAt); err != nil {
			exchangeRows.Close()
			return controlplane.UsageLogDetailRecord{}, fmt.Errorf("scan Operator Usage HTTP exchange: %w", err)
		}
		if err := json.Unmarshal(requestHeaders, &item.RequestHeaders); err != nil {
			exchangeRows.Close()
			return controlplane.UsageLogDetailRecord{}, fmt.Errorf("decode Operator Usage HTTP request headers: %w", err)
		}
		if err := json.Unmarshal(responseHeaders, &item.Headers); err != nil {
			exchangeRows.Close()
			return controlplane.UsageLogDetailRecord{}, fmt.Errorf("decode Operator Usage HTTP exchange headers: %w", err)
		}
		item.CreatedAt = createdAt.UTC()
		exchanges = append(exchanges, item)
	}
	if err := exchangeRows.Err(); err != nil {
		exchangeRows.Close()
		return controlplane.UsageLogDetailRecord{}, fmt.Errorf("iterate Operator Usage HTTP exchanges: %w", err)
	}
	exchangeRows.Close()
	providerExchangeRows, err := tx.Query(ctx, `
		SELECT request_id, attempt_id, operation, method, path,
		       request_content_type, request_headers, request_body, request_body_state,
		       response_status, response_content_type, response_headers, response_body, response_body_state, created_at
		FROM operator_usage_provider_http_exchanges
		WHERE tenant_id = $1 AND job_id = $2
		ORDER BY created_at ASC, request_id ASC
		LIMIT 100`, tenant, jobID)
	if err != nil {
		return controlplane.UsageLogDetailRecord{}, fmt.Errorf("list Operator Usage Provider HTTP exchanges: %w", err)
	}
	providerExchanges := make([]controlplane.UsageProviderHTTPExchange, 0, 8)
	for providerExchangeRows.Next() {
		var item controlplane.UsageProviderHTTPExchange
		var requestHeaders, responseHeaders []byte
		var responseStatus pgtype.Int4
		var createdAt time.Time
		if err := providerExchangeRows.Scan(
			&item.RequestID, &item.AttemptID, &item.Operation, &item.Method, &item.Path,
			&item.RequestContentType, &requestHeaders, &item.RequestBody, &item.RequestBodyState,
			&responseStatus, &item.ResponseContentType, &responseHeaders, &item.ResponseBody, &item.ResponseBodyState, &createdAt,
		); err != nil {
			providerExchangeRows.Close()
			return controlplane.UsageLogDetailRecord{}, fmt.Errorf("scan Operator Usage Provider HTTP exchange: %w", err)
		}
		if err := json.Unmarshal(requestHeaders, &item.RequestHeaders); err != nil {
			providerExchangeRows.Close()
			return controlplane.UsageLogDetailRecord{}, fmt.Errorf("decode Operator Usage Provider HTTP request headers: %w", err)
		}
		if err := json.Unmarshal(responseHeaders, &item.ResponseHeaders); err != nil {
			providerExchangeRows.Close()
			return controlplane.UsageLogDetailRecord{}, fmt.Errorf("decode Operator Usage Provider HTTP response headers: %w", err)
		}
		if responseStatus.Valid {
			value := int(responseStatus.Int32)
			item.ResponseStatus = &value
		}
		item.CreatedAt = createdAt.UTC()
		providerExchanges = append(providerExchanges, item)
	}
	if err := providerExchangeRows.Err(); err != nil {
		providerExchangeRows.Close()
		return controlplane.UsageLogDetailRecord{}, fmt.Errorf("iterate Operator Usage Provider HTTP exchanges: %w", err)
	}
	providerExchangeRows.Close()
	result := controlplane.UsageLogDetailRecord{UsageLogRecord: rows[0], Prompt: prompt.Prompt, PromptTruncated: prompt.PromptTruncated,
		ErrorCode: prompt.ErrorCode, ErrorMessage: prompt.ErrorMessage,
		ImageRequest: prompt.ImageRequest, ImageResult: prompt.ImageResult,
		Exchanges: exchanges, ProviderExchanges: providerExchanges,
		Attempts: make([]controlplane.UsageAttempt, 0, min(len(attempts), 100)), Artifacts: make([]controlplane.UsageArtifact, 0, min(len(artifacts), 100)), AttemptsTruncated: len(attempts) > 100, ArtifactsTruncated: len(artifacts) > 100}
	for _, row := range attempts[:min(len(attempts), 100)] {
		created, err := requiredTimestamp(row.CreatedAt)
		if err != nil {
			return controlplane.UsageLogDetailRecord{}, err
		}
		result.Attempts = append(result.Attempts, controlplane.UsageAttempt{ID: row.ID, Sequence: int(row.Sequence), ChannelID: row.ChannelID, ChannelName: row.ChannelName,
			Protocol: row.Protocol, UpstreamModelID: row.UpstreamModelID, Status: row.Status, ProviderRequestID: row.ProviderRequestID,
			UpstreamStatus: int(row.UpstreamStatus), FailureClass: row.FailureClass, RetryScope: row.RetryScope, ProviderLiability: row.ProviderLiability,
			ErrorCode: row.ErrorCode, ErrorMessage: row.ErrorMessage, CreatedAt: created, SubmittedAt: usageTimestamp(row.SubmittedAt), TerminalAt: usageTimestamp(row.TerminalAt)})
	}
	for _, row := range artifacts[:min(len(artifacts), 100)] {
		item, err := usageOutputMetadata(row)
		if err != nil {
			return controlplane.UsageLogDetailRecord{}, err
		}
		result.Artifacts = append(result.Artifacts, item)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.UsageLogDetailRecord{}, err
	}
	return result, nil
}

// ListUsageArtifacts returns one bounded metadata projection for all requested
// Jobs. It deliberately excludes object keys and bytes; the Media Center uses
// the returned artifact IDs to fetch content through the ownership-checked
// artifact endpoint.
func (repository *OperatorRepository) ListUsageArtifacts(ctx context.Context, tenant string, jobIDs []string, managedImagesOnly bool) (map[string][]controlplane.UsageArtifact, error) {
	if repository == nil || repository.queries == nil || tenant == "" || len(jobIDs) > controlplane.MaxPageLimit {
		return nil, fmt.Errorf("usage artifact projection requires a repository, tenant and bounded job page")
	}
	if len(jobIDs) == 0 {
		return map[string][]controlplane.UsageArtifact{}, nil
	}
	rows, err := repository.queries.ListOperatorUsageArtifactsByJobs(ctx, postgresdb.ListOperatorUsageArtifactsByJobsParams{TenantID: tenant, JobIds: jobIDs, PerJobLimit: 100, ManagedImagesOnly: managedImagesOnly})
	if err != nil {
		return nil, fmt.Errorf("list operator Usage Artifacts: %w", err)
	}
	result := make(map[string][]controlplane.UsageArtifact, len(jobIDs))
	for _, row := range rows {
		item, err := usageOutputMetadata(row)
		if err != nil {
			return nil, err
		}
		result[row.JobID] = append(result[row.JobID], item)
	}
	return result, nil
}

// ListUsagePreviewURLs extracts sanitized public image URLs for succeeded
// direct-URL Jobs that intentionally stored no Output Artifacts.
func (repository *OperatorRepository) ListUsagePreviewURLs(ctx context.Context, tenant string, jobIDs []string) (map[string][]string, error) {
	if repository == nil || repository.pool == nil || tenant == "" || len(jobIDs) > controlplane.MaxPageLimit {
		return nil, fmt.Errorf("usage preview URL projection requires a repository, tenant and bounded job page")
	}
	if len(jobIDs) == 0 {
		return map[string][]string{}, nil
	}
	result := make(map[string][]string, len(jobIDs))
	appendJobURLs := func(jobID string, candidates []string) {
		existing := result[jobID]
		for _, candidate := range candidates {
			if len(existing) >= 8 {
				break
			}
			duplicate := false
			for _, item := range existing {
				if item == candidate {
					duplicate = true
					break
				}
			}
			if !duplicate {
				existing = append(existing, candidate)
			}
		}
		if len(existing) > 0 {
			result[jobID] = existing
		}
	}
	clientRows, err := repository.pool.Query(ctx, `
		SELECT job_id, response_body, response_body_state
		FROM operator_usage_http_exchanges
		WHERE tenant_id = $1 AND job_id = ANY($2::text[])
		  AND response_status BETWEEN 200 AND 299
		  AND response_body_state = 'complete'
		ORDER BY job_id, created_at DESC, request_id DESC
		LIMIT 200`, tenant, jobIDs)
	if err != nil {
		return nil, fmt.Errorf("list operator usage client preview URLs: %w", err)
	}
	for clientRows.Next() {
		var jobID, body, bodyState string
		if scanErr := clientRows.Scan(&jobID, &body, &bodyState); scanErr != nil {
			clientRows.Close()
			return nil, fmt.Errorf("scan operator usage client preview URLs: %w", scanErr)
		}
		appendJobURLs(jobID, controlplane.ExtractUsagePreviewURLs(body, bodyState))
	}
	if err := clientRows.Err(); err != nil {
		clientRows.Close()
		return nil, fmt.Errorf("iterate operator usage client preview URLs: %w", err)
	}
	clientRows.Close()

	missing := make([]string, 0, len(jobIDs))
	for _, jobID := range jobIDs {
		if len(result[jobID]) == 0 {
			missing = append(missing, jobID)
		}
	}
	if len(missing) == 0 {
		return result, nil
	}
	providerRows, err := repository.pool.Query(ctx, `
		SELECT job_id, response_body, response_body_state
		FROM operator_usage_provider_http_exchanges
		WHERE tenant_id = $1 AND job_id = ANY($2::text[])
		  AND operation <> 'cancel'
		  AND response_status BETWEEN 200 AND 299
		  AND response_body_state = 'complete'
		ORDER BY job_id, created_at DESC, request_id DESC
		LIMIT 200`, tenant, missing)
	if err != nil {
		return nil, fmt.Errorf("list operator usage provider preview URLs: %w", err)
	}
	for providerRows.Next() {
		var jobID, body, bodyState string
		if scanErr := providerRows.Scan(&jobID, &body, &bodyState); scanErr != nil {
			providerRows.Close()
			return nil, fmt.Errorf("scan operator usage provider preview URLs: %w", scanErr)
		}
		appendJobURLs(jobID, controlplane.ExtractUsagePreviewURLs(body, bodyState))
	}
	if err := providerRows.Err(); err != nil {
		providerRows.Close()
		return nil, fmt.Errorf("iterate operator usage provider preview URLs: %w", err)
	}
	providerRows.Close()
	return result, nil
}

func (repository *OperatorRepository) DeleteUsageArtifacts(ctx context.Context, tenant string, artifacts []controlplane.UsageArtifactIdentity) (int, error) {
	if repository == nil || repository.pool == nil || repository.queries == nil || tenant == "" || len(artifacts) < 1 || len(artifacts) > controlplane.MaxPageLimit {
		return 0, fmt.Errorf("usage artifact delete requires a repository, tenant and bounded item list")
	}
	itemsJSON, err := json.Marshal(artifacts)
	if err != nil {
		return 0, fmt.Errorf("encode usage artifact deletion identities: %w", err)
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, fmt.Errorf("begin usage artifact deletion: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	queries := repository.queries.WithTx(tx)
	locked, err := queries.LockOperatorUsageArtifactsForDeletion(ctx, postgresdb.LockOperatorUsageArtifactsForDeletionParams{TenantID: tenant, Artifacts: string(itemsJSON)})
	if err != nil {
		return 0, fmt.Errorf("lock usage artifacts for deletion: %w", err)
	}
	external, err := queries.LockOperatorUsageExternalImagesForDeletion(ctx, postgresdb.LockOperatorUsageExternalImagesForDeletionParams{TenantID: tenant, Artifacts: string(itemsJSON)})
	if err != nil {
		return 0, fmt.Errorf("lock external usage images for removal: %w", err)
	}
	matched := make(map[string]struct{}, len(artifacts))
	addMatch := func(jobID, artifactID string) bool {
		key := jobID + ":" + artifactID
		if _, exists := matched[key]; exists {
			return false
		}
		matched[key] = struct{}{}
		return true
	}
	for _, item := range locked {
		if item.JobID == nil || !addMatch(*item.JobID, item.ID) {
			return 0, controlplane.ErrUsageArtifactConflict
		}
	}
	for _, item := range external {
		if !addMatch(item.JobID, item.ID) {
			return 0, controlplane.ErrUsageArtifactConflict
		}
	}
	if len(matched) != len(artifacts) {
		return 0, controlplane.ErrUsageArtifactConflict
	}
	queued, err := queries.MarkOperatorUsageArtifactsDeletePending(ctx, postgresdb.MarkOperatorUsageArtifactsDeletePendingParams{TenantID: tenant, Artifacts: string(itemsJSON)})
	if err != nil {
		return 0, fmt.Errorf("mark usage artifacts for deletion: %w", err)
	}
	if queued != int64(len(locked)) {
		return 0, controlplane.ErrUsageArtifactConflict
	}
	removed, err := queries.DeleteOperatorUsageExternalImages(ctx, postgresdb.DeleteOperatorUsageExternalImagesParams{TenantID: tenant, Artifacts: string(itemsJSON)})
	if err != nil {
		return 0, fmt.Errorf("remove external usage image links: %w", err)
	}
	if removed != int64(len(external)) {
		return 0, controlplane.ErrUsageArtifactConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit usage artifact deletion: %w", err)
	}
	return len(artifacts), nil
}

func usageOutputMetadata(row postgresdb.ListOperatorUsageArtifactsByJobsRow) (controlplane.UsageArtifact, error) {
	created, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.UsageArtifact{}, fmt.Errorf("decode Usage Artifact %s: %w", row.ID, err)
	}
	return controlplane.UsageArtifact{ID: row.ID, ContentStatus: row.ContentStatus, RetentionStatus: row.RetentionStatus,
		MediaType: row.MediaType, StorageLocation: row.StorageLocation, SizeBytes: row.SizeBytes, Width: usageDimension(row.Width), Height: usageDimension(row.Height),
		CreatedAt: created, ExpiresAt: usageTimestamp(row.ExpiresAt)}, nil
}
