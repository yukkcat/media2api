package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/intake"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

type OperatorRepository struct {
	pool    *pgxpool.Pool
	queries *postgresdb.Queries
}

func NewOperatorRepository(pool *pgxpool.Pool) (*OperatorRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return &OperatorRepository{pool: pool, queries: postgresdb.New(pool)}, nil
}

func (repository *OperatorRepository) ListTenants(ctx context.Context, query controlplane.ListQuery) ([]controlplane.TenantRecord, error) {
	if err := repository.validate(query, false, false); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorTenants(ctx, postgresdb.ListOperatorTenantsParams{AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator Tenants: %w", err)
	}
	result := make([]controlplane.TenantRecord, len(rows))
	for index, row := range rows {
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Tenant %d: %w", index, err)
		}
		result[index] = controlplane.TenantRecord{ID: row.ID, Name: row.Name, Status: row.Status, CreatedAt: createdAt, UpdatedAt: updatedAt}
	}
	return result, nil
}

func (repository *OperatorRepository) ListClientKeys(ctx context.Context, query controlplane.ListQuery) ([]controlplane.ClientKeyRecord, error) {
	if err := repository.validate(query, true, false); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorClientKeys(ctx, postgresdb.ListOperatorClientKeysParams{TenantID: query.TenantID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator Client Keys: %w", err)
	}
	result := make([]controlplane.ClientKeyRecord, len(rows))
	for index, row := range rows {
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Client Key %d: %w", index, err)
		}
		result[index] = controlplane.ClientKeyRecord{
			ID: row.ID, TenantID: row.TenantID,
			KeyPrefix: row.KeyPrefix, Status: row.Status, ConfigVersion: row.ConfigVersion,

			ProtocolMode: row.ProtocolMode, AllowedProtocols: append([]string{}, row.AllowedProtocols...),
			AllowedModels: append([]string(nil), row.AllowedModels...), CreatedAt: createdAt, UpdatedAt: updatedAt,
			LastUsedAt: optionalTimestamp(row.LastUsedAt),
		}
	}
	return result, nil
}

func (repository *OperatorRepository) ListPublicModels(ctx context.Context, query controlplane.ListQuery) ([]controlplane.PublicModelRecord, error) {
	if err := repository.validate(query, true, false); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorPublicModels(ctx, postgresdb.ListOperatorPublicModelsParams{TenantID: query.TenantID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator Public Models: %w", err)
	}
	result := make([]controlplane.PublicModelRecord, len(rows))
	for index, row := range rows {
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Public Model %d: %w", index, err)
		}
		result[index] = controlplane.PublicModelRecord{ID: row.ID, TenantID: row.TenantID, PublicID: row.PublicID, Status: row.Status, ActiveRevisionID: row.ActiveRevisionID, CreatedAt: createdAt, UpdatedAt: updatedAt}
	}
	return result, nil
}

func (repository *OperatorRepository) ListModelRevisions(ctx context.Context, query controlplane.ListQuery) ([]controlplane.ModelRevisionRecord, error) {
	if err := repository.validate(query, true, true); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorModelRevisions(ctx, postgresdb.ListOperatorModelRevisionsParams{TenantID: query.TenantID, ParentID: query.ParentID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator Model Revisions: %w", err)
	}
	result := make([]controlplane.ModelRevisionRecord, len(rows))
	for index, row := range rows {
		capabilities, err := decodeCapabilities(row.Capabilities)
		if err != nil {
			return nil, fmt.Errorf("decode Model Revision %d: %w", index, err)
		}
		createdAt, err := requiredTimestamp(row.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Model Revision %d: %w", index, err)
		}
		result[index] = controlplane.ModelRevisionRecord{
			ID: row.ID, TenantID: row.TenantID, PublicModelID: row.PublicModelID,
			Revision: int(row.Revision), Status: row.Status, SchedulingDomainID: row.SchedulingDomainID,
			Capabilities: capabilities,

			PartialOutputPolicy: row.PartialOutputPolicy,
			CreatedAt:           createdAt,
		}
	}
	return result, nil
}

func (repository *OperatorRepository) ListChannels(ctx context.Context, query controlplane.ListQuery) ([]controlplane.ChannelRecord, error) {
	if err := repository.validate(query, true, false); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorChannels(ctx, postgresdb.ListOperatorChannelsParams{TenantID: query.TenantID, AfterID: query.AfterID, ReadLimit: int32(query.Limit), AdapterRevision: query.AdapterRevision, Protocol: query.Protocol})
	if err != nil {
		return nil, fmt.Errorf("list operator Channels: %w", err)
	}
	result := make([]controlplane.ChannelRecord, len(rows))
	for index, row := range rows {
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Channel %d: %w", index, err)
		}
		result[index] = controlplane.ChannelRecord{ID: row.ID, TenantID: row.TenantID, Name: row.Name, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision, PluginID: row.PluginID, PluginVersion: row.PluginVersion, BaseURL: row.BaseUrl, Status: row.Status, ConfigVersion: row.ConfigVersion, Priority: int(row.Priority), Weight: int(row.Weight), MaxRemoteOperations: int(row.MaxRemoteOperations), TotalCount: row.TotalCount, ModelCount: row.ModelCount, CreatedAt: createdAt, UpdatedAt: updatedAt}
	}
	return result, nil
}

func (repository *OperatorRepository) ListCredentials(ctx context.Context, query controlplane.ListQuery) ([]controlplane.CredentialRecord, error) {
	if err := repository.validate(query, true, true); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorCredentials(ctx, postgresdb.ListOperatorCredentialsParams{TenantID: query.TenantID, ParentID: query.ParentID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator Credentials: %w", err)
	}
	result := make([]controlplane.CredentialRecord, len(rows))
	for index, row := range rows {
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Credential %d: %w", index, err)
		}
		result[index] = controlplane.CredentialRecord{
			ID: row.ID, TenantID: row.TenantID, ChannelID: row.ChannelID, Name: row.Name,
			SecretConfigured: row.SecretConfigured, KeyVersion: row.KeyVersion, Status: row.Status, ConfigVersion: row.ConfigVersion,
			Priority: int(row.Priority), Weight: int(row.Weight),
			CreatedAt: createdAt, UpdatedAt: updatedAt,
		}
	}
	return result, nil
}

func (repository *OperatorRepository) ListRoutes(ctx context.Context, query controlplane.ListQuery) ([]controlplane.RouteRecord, error) {
	if err := repository.validate(query, true, true); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ListOperatorRoutes(ctx, postgresdb.ListOperatorRoutesParams{TenantID: query.TenantID, ParentID: query.ParentID, AfterID: query.AfterID, ReadLimit: int32(query.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list operator Routes: %w", err)
	}
	result := make([]controlplane.RouteRecord, len(rows))
	for index, row := range rows {
		createdAt, err := requiredTimestamp(row.CreatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Route %d: %w", index, err)
		}
		result[index] = controlplane.RouteRecord{
			TenantID: row.TenantID, ModelRevisionID: row.ModelRevisionID, ChannelID: row.ChannelID,
			Priority: int(row.RoutePriority), Weight: int(row.RouteWeight), UpstreamModelID: row.UpstreamModelID,
			AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision,

			Status: row.Status, CreatedAt: createdAt,
		}
	}
	return result, nil
}

func (repository *OperatorRepository) ListUsageLogs(ctx context.Context, query controlplane.UsageLogQuery) ([]controlplane.UsageLogRecord, error) {
	if err := repository.validate(query.ListQuery, true, false); err != nil {
		return nil, err
	}
	statuses := query.Statuses
	if statuses == nil {
		statuses = []string{}
	}
	timeField := query.TimeField
	if timeField == "" {
		timeField = "created_at"
	}
	rows, err := repository.queries.ListOperatorUsageLogs(ctx, postgresdb.ListOperatorUsageLogsParams{TenantID: query.TenantID, AfterID: query.AfterID, ReadLimit: int32(query.Limit),
		Statuses: statuses, DeliveryMode: query.DeliveryMode, TimeField: timeField, Model: query.Model, ClientKeyID: query.ClientKeyID, ChannelID: query.ChannelID, JobID: query.JobID,
		ChannelOutcome: query.ChannelOutcome,
		CreatedFrom:    optionalUsageTimestamp(query.From), CreatedTo: optionalUsageTimestamp(query.To), Search: query.Search, IncludeHidden: query.IncludeHidden, ManagedImagesOnly: query.ManagedImagesOnly})
	if err != nil {
		return nil, fmt.Errorf("list operator Usage Logs: %w", err)
	}
	result := make([]controlplane.UsageLogRecord, len(rows))
	for index, row := range rows {
		createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
		if err != nil {
			return nil, fmt.Errorf("decode Usage Log %d: %w", index, err)
		}
		var terminalAt *time.Time
		if row.TerminalAt.Valid {
			value := row.TerminalAt.Time.UTC()
			terminalAt = &value
		}
		var channelID, providerProtocol, upstreamModelID *string
		if row.ChannelID != "" {
			value := row.ChannelID
			channelID = &value
		}
		if row.ProviderProtocol != "" {
			value := row.ProviderProtocol
			providerProtocol = &value
		}
		if row.UpstreamModelID != "" {
			value := row.UpstreamModelID
			upstreamModelID = &value
		}
		var deliveredOutputs *int
		if row.Status == "SUCCEEDED" {
			value := int(row.DeliveredOutputs)
			deliveredOutputs = &value
		}
		result[index] = controlplane.UsageLogRecord{
			ID: row.ID, TenantID: row.TenantID, ClientKeyID: row.ClientKeyID,
			ClientKeyPrefix: row.ClientKeyPrefix, PublicModelID: row.PublicModelID,
			RequestID: row.RequestID, ClientProtocol: row.ClientProtocol, Status: row.Status,
			MediaKind: row.MediaKind, Operation: row.Operation, IsStream: row.IsStream,
			CreatedAt: createdAt, UpdatedAt: updatedAt, TerminalAt: terminalAt,
			ExpectedOutputs: int(row.ExpectedOutputs), ArtifactCount: int(row.ArtifactCount), DeliveredOutputs: deliveredOutputs,
			ClientStatusCode: usageHTTPStatus(row.ClientStatusCode), UpstreamStatusCode: usageHTTPStatus(row.UpstreamStatusCode),
			InputTokens: optionalUsageText(row.InputTokens), OutputTokens: optionalUsageText(row.OutputTokens),
			ResponseFormat: row.ResponseFormat, DeliveryMode: row.DeliveryMode,
			UpstreamDeliveryFormat: row.UpstreamDeliveryFormat, StorageProfileName: row.StorageProfileName,
			ChannelID: channelID, ChannelName: row.ChannelName,
			ProviderProtocol: providerProtocol, UpstreamModelID: upstreamModelID,
		}
	}
	return result, nil
}

func usageHTTPStatus(value int32) *int {
	if value < 100 || value > 599 {
		return nil
	}
	status := int(value)
	return &status
}

func optionalUsageText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (repository *OperatorRepository) HideUsageLogs(ctx context.Context, tenant string, jobIDs []string) (int, error) {
	if repository == nil || repository.queries == nil || tenant == "" || len(jobIDs) == 0 || len(jobIDs) > controlplane.MaxPageLimit {
		return 0, fmt.Errorf("usage log hide requires a repository, tenant and bounded job list")
	}
	hidden, err := repository.queries.HideOperatorUsageLogs(ctx, postgresdb.HideOperatorUsageLogsParams{TenantID: tenant, JobIds: jobIDs})
	if err != nil {
		return 0, fmt.Errorf("hide operator usage logs: %w", err)
	}
	return int(hidden), nil
}

func (repository *OperatorRepository) validate(query controlplane.ListQuery, tenantRequired, parentRequired bool) error {
	if repository == nil || repository.queries == nil {
		return fmt.Errorf("PostgreSQL Operator Repository is not configured")
	}
	if query.Limit < 1 || query.Limit > controlplane.MaxPageLimit+1 {
		return fmt.Errorf("operator read limit must be between 1 and %d", controlplane.MaxPageLimit+1)
	}
	if tenantRequired && query.TenantID == "" {
		return fmt.Errorf("operator Tenant identity is required")
	}
	if parentRequired && query.ParentID == "" {
		return fmt.Errorf("operator parent identity is required")
	}
	return nil
}

func requiredTimes(first, second pgtype.Timestamptz) (time.Time, time.Time, error) {
	firstValue, err := requiredTimestamp(first)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	secondValue, err := requiredTimestamp(second)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return firstValue, secondValue, nil
}

func requiredTimestamp(value pgtype.Timestamptz) (time.Time, error) {
	if !value.Valid {
		return time.Time{}, fmt.Errorf("required timestamp is NULL")
	}
	return value.Time.UTC(), nil
}

func optionalTimestamp(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	result := value.Time.UTC()
	return &result
}

var _ controlplane.CatalogRepository = (*OperatorRepository)(nil)

// CreateChannel persists one operator-owned upstream Channel. The manager has
// already normalized the request and generated a canonical ULID; PostgreSQL
// remains authoritative for Tenant ownership and uniqueness.
func (repository *OperatorRepository) CreateChannel(ctx context.Context, request controlplane.ChannelCreate, id string) (controlplane.ChannelRecord, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.ChannelRecord{}, controlplane.ErrProviderConfigUnavailable
	}
	return providerStatusTxTransaction(ctx, repository, func(ctx context.Context, tx pgx.Tx, queries *postgresdb.Queries) (controlplane.ChannelRecord, error) {
		if err := validateChannelProtocolPlugin(ctx, tx, request.Protocol, request.AdapterRevision, request.TemplateRevision); err != nil {
			return controlplane.ChannelRecord{}, err
		}
		if err := validateChannelPackageBinding(ctx, tx, request.PluginID, request.PluginVersion, request.Protocol, request.AdapterRevision, request.TemplateRevision, request); err != nil {
			return controlplane.ChannelRecord{}, err
		}
		return insertOperatorChannel(ctx, queries, request, id)
	})
}

func insertOperatorChannel(ctx context.Context, queries *postgresdb.Queries, request controlplane.ChannelCreate, id string) (controlplane.ChannelRecord, error) {
	if request.Weight == 0 {
		request.Weight = 1
	}
	row, err := queries.InsertOperatorChannel(ctx, postgresdb.InsertOperatorChannelParams{
		ID: id, TenantID: request.TenantID, Name: request.Name, Protocol: request.Protocol,
		AdapterRevision:  request.AdapterRevision,
		TemplateRevision: request.TemplateRevision,
		PluginID:         request.PluginID, PluginVersion: request.PluginVersion,
		Priority: int32(request.Priority), Weight: int32(request.Weight),
		BaseUrl: request.BaseURL, Status: request.Status, MaxRemoteOperations: int32(request.MaxRemoteOperations),
	})
	if err != nil {
		return controlplane.ChannelRecord{}, translateProviderConfigWriteError(err, "insert Channel")
	}
	createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return controlplane.ChannelRecord{}, fmt.Errorf("decode created Channel: %w", err)
	}
	return controlplane.ChannelRecord{ID: row.ID, TenantID: row.TenantID, Name: row.Name, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision, PluginID: row.PluginID, PluginVersion: row.PluginVersion, BaseURL: row.BaseUrl, Status: row.Status, ConfigVersion: row.ConfigVersion, Priority: int(row.Priority), Weight: int(row.Weight), MaxRemoteOperations: int(row.MaxRemoteOperations), CreatedAt: createdAt, UpdatedAt: updatedAt}, nil
}

// CreateChannelWithCredential commits connection and first credential together.
// No channel is left behind when credential persistence fails.
func (repository *OperatorRepository) CreateChannelWithCredential(ctx context.Context, request controlplane.ChannelCreate, id string, credential controlplane.CredentialCreate, credentialID string, envelope []byte) (controlplane.ChannelRecord, error) {
	if request.InitialCredential != nil || credential.TenantID != request.TenantID || credential.ChannelID != id {
		return controlplane.ChannelRecord{}, controlplane.ErrInvalidArgument
	}
	return providerStatusTxTransaction(ctx, repository, func(ctx context.Context, tx pgx.Tx, queries *postgresdb.Queries) (controlplane.ChannelRecord, error) {
		if err := validateChannelProtocolPlugin(ctx, tx, request.Protocol, request.AdapterRevision, request.TemplateRevision); err != nil {
			return controlplane.ChannelRecord{}, err
		}
		if err := validateChannelPackageBinding(ctx, tx, request.PluginID, request.PluginVersion, request.Protocol, request.AdapterRevision, request.TemplateRevision, request); err != nil {
			return controlplane.ChannelRecord{}, err
		}
		transaction := &OperatorRepository{queries: queries}
		channel, err := insertOperatorChannel(ctx, queries, request, id)
		if err != nil {
			return controlplane.ChannelRecord{}, err
		}
		if _, err := transaction.CreateCredential(ctx, credential, credentialID, envelope); err != nil {
			return controlplane.ChannelRecord{}, err
		}
		return channel, nil
	})
}

// CreateCredential persists only an encrypted Provider Credential envelope.
// It intentionally accepts the envelope rather than plaintext secret bytes.
func (repository *OperatorRepository) CreateCredential(ctx context.Context, request controlplane.CredentialCreate, id string, envelope []byte) (controlplane.CredentialRecord, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.CredentialRecord{}, controlplane.ErrProviderConfigUnavailable
	}
	if repository.pool != nil {
		return providerStatusTransaction(ctx, repository, func(ctx context.Context, queries *postgresdb.Queries) (controlplane.CredentialRecord, error) {
			if _, err := queries.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: request.TenantID, ID: request.ChannelID}); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return controlplane.CredentialRecord{}, controlplane.ErrChannelNotFound
				}
				return controlplane.CredentialRecord{}, providerStatusWriteError("lock Credential channel", err)
			}
			return (&OperatorRepository{queries: queries}).CreateCredential(ctx, request, id, envelope)
		})
	}
	if request.Status == "ACTIVE" {
		current, err := repository.queries.LockOperatorActiveChannelCredentials(ctx, postgresdb.LockOperatorActiveChannelCredentialsParams{TenantID: request.TenantID, ChannelID: request.ChannelID})
		if err != nil {
			return controlplane.CredentialRecord{}, providerStatusWriteError("read current channel Key", err)
		}
		if len(current) != 0 {
			return controlplane.CredentialRecord{}, controlplane.ErrCredentialConflict
		}
	}
	keyVersion := request.KeyVersion
	row, err := repository.queries.InsertOperatorCredential(ctx, postgresdb.InsertOperatorCredentialParams{
		ID: id, TenantID: request.TenantID, ChannelID: request.ChannelID, Name: request.Name,
		SecretEnvelope: append([]byte(nil), envelope...), KeyVersion: &keyVersion, Status: request.Status,
		Priority: int32(request.Priority), Weight: int32(request.Weight),
	})
	if err != nil {
		return controlplane.CredentialRecord{}, translateProviderConfigWriteError(err, "insert Credential")
	}
	createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return controlplane.CredentialRecord{}, fmt.Errorf("decode created Credential: %w", err)
	}
	return controlplane.CredentialRecord{
		ID: row.ID, TenantID: row.TenantID, ChannelID: row.ChannelID, Name: row.Name,
		SecretConfigured: row.SecretConfigured, KeyVersion: row.KeyVersion, Status: row.Status, ConfigVersion: row.ConfigVersion,
		Priority: int(row.Priority), Weight: int(row.Weight),
		CreatedAt: createdAt, UpdatedAt: updatedAt,
	}, nil
}

// CreateRoute persists one Model Revision to Channel binding. The Route
// Candidate has a composite identity, so the control-plane manager does not
// allocate an ID; PostgreSQL enforces parent ownership, uniqueness, and the
// built-in/custom Protocol Template trigger in the same statement.
func (repository *OperatorRepository) CreateRoute(ctx context.Context, request controlplane.RouteCreate) (controlplane.RouteRecord, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.RouteRecord{}, controlplane.ErrRouteConfigUnavailable
	}
	row, err := repository.queries.InsertOperatorRoute(ctx, postgresdb.InsertOperatorRouteParams{
		TenantID: request.TenantID, ModelRevisionID: request.ModelRevisionID, ChannelID: request.ChannelID,
		RoutePriority: int32(request.Priority), RouteWeight: int32(request.Weight),
		UpstreamModelID: request.UpstreamModelID, AdapterRevision: request.AdapterRevision,
		TemplateRevision: request.TemplateRevision,

		Status: request.Status,
	})
	if err != nil {
		return controlplane.RouteRecord{}, translateRouteConfigWriteError(err, "insert Route Candidate")
	}
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.RouteRecord{}, fmt.Errorf("decode created Route Candidate: %w", err)
	}
	return controlplane.RouteRecord{
		TenantID: row.TenantID, ModelRevisionID: row.ModelRevisionID, ChannelID: row.ChannelID,
		Priority: int(row.RoutePriority), Weight: int(row.RouteWeight), UpstreamModelID: row.UpstreamModelID,
		AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision,

		Status: row.Status, CreatedAt: createdAt,
	}, nil
}

// CreateClientKey creates the credential and all Public Model grants in one
// transaction. The token itself never crosses this adapter boundary: only its
// lookup prefix and peppered HMAC verifier are persisted.
func (repository *OperatorRepository) CreateClientKey(ctx context.Context, request controlplane.ClientKeyCreate, id, keyPrefix string, secretHash []byte, modelIDs []string) (controlplane.ClientKeyRecord, error) {
	return repository.createClientKey(ctx, request, id, keyPrefix, secretHash, nil, nil, modelIDs)
}

// CreateClientKeyWithSecret persists the verifier and the encrypted envelope
// in one transaction. The envelope is never returned by this repository.
func (repository *OperatorRepository) CreateClientKeyWithSecret(ctx context.Context, request controlplane.ClientKeyCreate, id, keyPrefix string, secretHash, secretEnvelope []byte, secretKeyVersion string, modelIDs []string) (controlplane.ClientKeyRecord, error) {
	return repository.createClientKey(ctx, request, id, keyPrefix, secretHash, secretEnvelope, &secretKeyVersion, modelIDs)
}

func (repository *OperatorRepository) createClientKey(ctx context.Context, request controlplane.ClientKeyCreate, id, keyPrefix string, secretHash, secretEnvelope []byte, secretKeyVersion *string, modelIDs []string) (controlplane.ClientKeyRecord, error) {
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyConfigUnavailable
	}
	mode, protocols, policyErr := intake.NormalizeProtocolPolicy(request.ProtocolMode, request.AllowedProtocols)
	if policyErr != nil {
		return controlplane.ClientKeyRecord{}, controlplane.ErrInvalidArgument
	}
	request.ProtocolMode, request.AllowedProtocols = mode, protocols
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return controlplane.ClientKeyRecord{}, translateDatabaseError("begin Client Key transaction", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	queries := repository.queries.WithTx(tx)
	_, err = queries.InsertOperatorClientKey(ctx, postgresdb.InsertOperatorClientKeyParams{
		ID: id, TenantID: request.TenantID,
		KeyPrefix: keyPrefix, SecretHash: append([]byte(nil), secretHash...), Status: request.Status,
		SecretEnvelope: append([]byte(nil), secretEnvelope...), SecretKeyVersion: secretKeyVersion,

		ProtocolMode: request.ProtocolMode, AllowedProtocols: append([]string{}, request.AllowedProtocols...),
	})
	if err != nil {
		return controlplane.ClientKeyRecord{}, translateClientKeyConfigWriteError(err, "insert Client Key")
	}
	for _, modelID := range modelIDs {
		if err := queries.InsertOperatorClientKeyGrant(ctx, postgresdb.InsertOperatorClientKeyGrantParams{
			TenantID: request.TenantID, ClientKeyID: id, PublicModelID: modelID,
		}); err != nil {
			return controlplane.ClientKeyRecord{}, translateClientKeyConfigWriteError(err, "insert Client Key Public Model grant")
		}
	}
	// Read the grants back through the public projection before committing so
	// the create response has the same AllowedModels semantics as list/read
	// responses (public model IDs, never database ULIDs).
	projected, err := queries.GetOperatorClientKey(ctx, postgresdb.GetOperatorClientKeyParams{
		TenantID: request.TenantID,
		ID:       id,
	})
	if err != nil {
		return controlplane.ClientKeyRecord{}, translateClientKeyConfigWriteError(err, "project created Client Key")
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientKeyRecord{}, translateDatabaseError("commit Client Key transaction", err)
	}
	return decodeOperatorClientKey(projected)
}

func (repository *OperatorRepository) GetClientKeySecret(ctx context.Context, tenantID, clientKeyID string) ([]byte, string, error) {
	if repository == nil || repository.queries == nil {
		return nil, "", controlplane.ErrClientKeyConfigUnavailable
	}
	row, err := repository.queries.GetOperatorClientKeySecret(ctx, postgresdb.GetOperatorClientKeySecretParams{TenantID: tenantID, ID: clientKeyID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", controlplane.ErrClientKeyNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("read Client Key secret: %w", err)
	}
	version := ""
	if row.SecretKeyVersion != nil {
		version = *row.SecretKeyVersion
	}
	return append([]byte(nil), row.SecretEnvelope...), version, nil
}

// SetClientKeyStatus serializes one key's configuration change with intake and
// other status writers. It never modifies accepted Jobs.
func (repository *OperatorRepository) SetClientKeyStatus(ctx context.Context, request controlplane.ClientKeyStatusUpdate) (controlplane.ClientKeyRecord, error) {
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyConfigUnavailable
	}
	// Bound pool acquisition and the whole transaction, including its projection.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("begin Client Key status transaction", err)
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer rollbackCancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', '2s', true), set_config('statement_timeout', '5s', true)`); err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("bound Client Key status transaction", err)
	}
	queries := repository.queries.WithTx(tx)
	current, err := queries.LockOperatorClientKeyStatus(ctx, postgresdb.LockOperatorClientKeyStatusParams{TenantID: request.TenantID, ID: request.ClientKeyID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyNotFound
	}
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("lock Client Key status", err)
	}
	// A stale caller must refresh even when its requested state already matches.
	if current.ConfigVersion != request.ExpectedVersion {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyVersionConflict
	}
	if current.Status != request.Status {
		changed, err := queries.UpdateOperatorClientKeyStatus(ctx, postgresdb.UpdateOperatorClientKeyStatusParams{
			TenantID: request.TenantID, ID: request.ClientKeyID, Status: request.Status, ExpectedVersion: request.ExpectedVersion,
		})
		if err != nil {
			return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("update Client Key status", err)
		}
		if changed != 1 {
			return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyVersionConflict
		}
		// Client-key status changes are configuration state, not user-facing audit records.
	}
	projected, err := queries.GetOperatorClientKey(ctx, postgresdb.GetOperatorClientKeyParams{TenantID: request.TenantID, ID: request.ClientKeyID})
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("project Client Key status", err)
	}
	record, err := decodeOperatorClientKey(projected)
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("decode Client Key status", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("commit Client Key status transaction", err)
	}
	return record, nil
}

// DeleteClientKey retires a caller credential while leaving the referenced
// row available to accepted Jobs and their historical usage records.
func (repository *OperatorRepository) DeleteClientKey(ctx context.Context, request controlplane.ClientKeyDelete) error {
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return controlplane.ErrClientKeyConfigUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return clientKeyStatusWriteError("begin Client Key deletion transaction", err)
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer rollbackCancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', '2s', true), set_config('statement_timeout', '5s', true)`); err != nil {
		return clientKeyStatusWriteError("bound Client Key deletion transaction", err)
	}
	queries := repository.queries.WithTx(tx)
	current, err := queries.LockOperatorClientKeyStatus(ctx, postgresdb.LockOperatorClientKeyStatusParams{TenantID: request.TenantID, ID: request.ClientKeyID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrClientKeyNotFound
	}
	if err != nil {
		return clientKeyStatusWriteError("lock Client Key deletion", err)
	}
	if current.ConfigVersion != request.ExpectedVersion {
		return controlplane.ErrClientKeyVersionConflict
	}
	changed, err := queries.DeleteOperatorClientKey(ctx, postgresdb.DeleteOperatorClientKeyParams{
		TenantID: request.TenantID, ID: request.ClientKeyID, ExpectedVersion: request.ExpectedVersion,
	})
	if err != nil {
		return clientKeyStatusWriteError("retire Client Key", err)
	}
	if changed != 1 {
		return controlplane.ErrClientKeyVersionConflict
	}
	if err := tx.Commit(ctx); err != nil {
		return clientKeyStatusWriteError("commit Client Key deletion transaction", err)
	}
	return nil
}

func (repository *OperatorRepository) SetClientKeyPolicy(ctx context.Context, request controlplane.ClientKeyPolicyUpdate) (controlplane.ClientKeyRecord, error) {
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyConfigUnavailable
	}
	// Bound pool acquisition and the whole transaction, including its projection.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("begin Client Key status transaction", err)
	}
	defer func() {
		rollbackCtx, rollbackCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer rollbackCancel()
		_ = tx.Rollback(rollbackCtx)
	}()
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', '2s', true), set_config('statement_timeout', '5s', true)`); err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("bound Client Key status transaction", err)
	}
	queries := repository.queries.WithTx(tx)
	current, err := queries.LockOperatorClientKeyStatus(ctx, postgresdb.LockOperatorClientKeyStatusParams{TenantID: request.TenantID, ID: request.ClientKeyID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyNotFound
	}
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("lock Client Key status", err)
	}
	// A stale caller must refresh even when its requested state already matches.
	if current.ConfigVersion != request.ExpectedVersion {
		return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyVersionConflict
	}
	modelIDs := append([]string{}, request.AllowedPublicModelIDs...)
	for index, modelID := range modelIDs {
		if strings.HasPrefix(modelID, "pm_") {
			modelIDs[index], err = controlplane.DecodeID(modelID, controlplane.IDPublicModel)
			if err != nil {
				return controlplane.ClientKeyRecord{}, controlplane.ErrInvalidArgument
			}
		}
	}
	slices.Sort(modelIDs)
	modelIDs = slices.Compact(modelIDs)
	if len(modelIDs) == 0 {
		return controlplane.ClientKeyRecord{}, controlplane.ErrInvalidArgument
	}
	var existing []string
	if err := tx.QueryRow(ctx, `SELECT ARRAY(SELECT public_model_id::text FROM client_key_model_grants WHERE tenant_id=$1 AND client_key_id=$2 ORDER BY public_model_id)`, request.TenantID, request.ClientKeyID).Scan(&existing); err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("read Client Key grants", err)
	}
	if current.ProtocolMode != request.ProtocolMode || !slices.Equal(current.AllowedProtocols, request.AllowedProtocols) || !slices.Equal(existing, modelIDs) {
		changed, err := queries.UpdateOperatorClientKeyPolicy(ctx, postgresdb.UpdateOperatorClientKeyPolicyParams{
			TenantID: request.TenantID, ID: request.ClientKeyID, ProtocolMode: request.ProtocolMode, AllowedProtocols: request.AllowedProtocols, ExpectedVersion: request.ExpectedVersion,
		})
		if err != nil {
			return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("update Client Key policy", err)
		}
		if changed != 1 {
			return controlplane.ClientKeyRecord{}, controlplane.ErrClientKeyVersionConflict
		}
		if !slices.Equal(existing, modelIDs) {
			if _, err := tx.Exec(ctx, `DELETE FROM client_key_model_grants WHERE tenant_id=$1 AND client_key_id=$2`, request.TenantID, request.ClientKeyID); err != nil {
				return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("replace Client Key grants", err)
			}
			for _, modelID := range modelIDs {
				if err := queries.InsertOperatorClientKeyGrant(ctx, postgresdb.InsertOperatorClientKeyGrantParams{TenantID: request.TenantID, ClientKeyID: request.ClientKeyID, PublicModelID: modelID}); err != nil {
					return controlplane.ClientKeyRecord{}, translateClientKeyConfigWriteError(err, "replace Client Key grant")
				}
			}
		}
	}

	projected, err := queries.GetOperatorClientKey(ctx, postgresdb.GetOperatorClientKeyParams{TenantID: request.TenantID, ID: request.ClientKeyID})
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("project Client Key status", err)
	}
	record, err := decodeOperatorClientKey(projected)
	if err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("decode Client Key status", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ClientKeyRecord{}, clientKeyStatusWriteError("commit Client Key status transaction", err)
	}
	return record, nil
}

func clientKeyStatusWriteError(operation string, err error) error {
	return fmt.Errorf("%w: %s: %w", controlplane.ErrClientKeyConfigUnavailable, operation, err)
}

func decodeOperatorClientKey(projected postgresdb.GetOperatorClientKeyRow) (controlplane.ClientKeyRecord, error) {
	createdAt, updatedAt, err := requiredTimes(projected.CreatedAt, projected.UpdatedAt)
	if err != nil {
		return controlplane.ClientKeyRecord{}, fmt.Errorf("decode Client Key: %w", err)
	}
	return controlplane.ClientKeyRecord{
		ID: projected.ID, TenantID: projected.TenantID,
		KeyPrefix: projected.KeyPrefix, Status: projected.Status, ConfigVersion: projected.ConfigVersion,

		ProtocolMode: projected.ProtocolMode, AllowedProtocols: append([]string{}, projected.AllowedProtocols...),
		AllowedModels: append([]string(nil), projected.AllowedModels...), CreatedAt: createdAt, UpdatedAt: updatedAt,
		LastUsedAt: optionalTimestamp(projected.LastUsedAt),
	}, nil
}

func (repository *OperatorRepository) CreatePublicModel(ctx context.Context, request controlplane.PublicModelCreate, id string) (controlplane.PublicModelRecord, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.PublicModelRecord{}, controlplane.ErrModelConfigUnavailable
	}
	row, err := repository.queries.InsertOperatorPublicModel(ctx, postgresdb.InsertOperatorPublicModelParams{
		ID: id, TenantID: request.TenantID, PublicID: request.PublicID, Status: request.Status,
	})
	if err != nil {
		return controlplane.PublicModelRecord{}, translateModelConfigWriteError(err, "insert Public Model")
	}
	createdAt, updatedAt, err := requiredTimes(row.CreatedAt, row.UpdatedAt)
	if err != nil {
		return controlplane.PublicModelRecord{}, fmt.Errorf("decode created Public Model: %w", err)
	}
	return controlplane.PublicModelRecord{ID: row.ID, TenantID: row.TenantID, PublicID: row.PublicID, Status: row.Status, ActiveRevisionID: row.ActiveRevisionID, CreatedAt: createdAt, UpdatedAt: updatedAt}, nil
}

// CreateModelRevision locks the parent Public Model for the entire transaction.
// This makes MAX(revision)+1 safe under concurrent operator requests and keeps
// first-revision activation atomic with the immutable Revision insert.
func (repository *OperatorRepository) CreateModelRevision(ctx context.Context, request controlplane.ModelRevisionCreate, id string) (controlplane.ModelRevisionRecord, error) {
	if repository == nil || repository.pool == nil || repository.queries == nil {
		return controlplane.ModelRevisionRecord{}, controlplane.ErrModelConfigUnavailable
	}
	capabilities, err := json.Marshal(capabilitiesDocument(request.Capabilities))
	if err != nil {
		return controlplane.ModelRevisionRecord{}, fmt.Errorf("encode Model Revision capabilities: %w", err)
	}
	tx, err := repository.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted, AccessMode: pgx.ReadWrite})
	if err != nil {
		return controlplane.ModelRevisionRecord{}, translateDatabaseError("begin Model Revision transaction", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	queries := repository.queries.WithTx(tx)
	parent, err := queries.LockOperatorPublicModel(ctx, postgresdb.LockOperatorPublicModelParams{TenantID: request.TenantID, ID: request.PublicModelID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ModelRevisionRecord{}, controlplane.ErrPublicModelNotFound
	}
	if err != nil {
		return controlplane.ModelRevisionRecord{}, translateDatabaseError("lock Public Model for Model Revision", err)
	}
	if parent.TenantID != request.TenantID {
		return controlplane.ModelRevisionRecord{}, controlplane.ErrPublicModelNotFound
	}
	if parent.Status != "ACTIVE" {
		return controlplane.ModelRevisionRecord{}, fmt.Errorf("%w: Public Model is disabled", controlplane.ErrInvalidArgument)
	}
	next, err := queries.NextOperatorModelRevision(ctx, postgresdb.NextOperatorModelRevisionParams{TenantID: request.TenantID, PublicModelID: request.PublicModelID})
	if err != nil {
		return controlplane.ModelRevisionRecord{}, translateDatabaseError("allocate Model Revision number", err)
	}
	if next < 1 {
		return controlplane.ModelRevisionRecord{}, fmt.Errorf("allocate Model Revision number: invalid next revision %d", next)
	}
	row, err := queries.InsertOperatorModelRevision(ctx, postgresdb.InsertOperatorModelRevisionParams{
		ID: id, TenantID: request.TenantID, PublicModelID: request.PublicModelID, Revision: next,
		Status: request.Status, SchedulingDomainID: request.SchedulingDomainID, Capabilities: capabilities,

		PartialOutputPolicy: request.PartialOutputPolicy,
	})
	if err != nil {
		return controlplane.ModelRevisionRecord{}, translateModelConfigWriteError(err, "insert Model Revision")
	}
	if parent.ActiveRevisionID == nil && request.Status == "PUBLISHED" {
		if err := queries.ActivateOperatorPublicModelRevision(ctx, postgresdb.ActivateOperatorPublicModelRevisionParams{
			RevisionID: &row.ID, TenantID: request.TenantID, PublicModelID: request.PublicModelID,
		}); err != nil {
			return controlplane.ModelRevisionRecord{}, translateModelConfigWriteError(err, "activate first Model Revision")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.ModelRevisionRecord{}, translateDatabaseError("commit Model Revision transaction", err)
	}
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.ModelRevisionRecord{}, fmt.Errorf("decode created Model Revision: %w", err)
	}
	return controlplane.ModelRevisionRecord{
		ID: row.ID, TenantID: row.TenantID, PublicModelID: row.PublicModelID, Revision: int(row.Revision), Status: row.Status,
		SchedulingDomainID: row.SchedulingDomainID, Capabilities: request.Capabilities,

		PartialOutputPolicy: row.PartialOutputPolicy,
		CreatedAt:           createdAt,
	}, nil
}

func translateProviderConfigWriteError(err error, operation string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrTenantNotFound
	}
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) {
		switch constraint.ConstraintName {
		case "channels_tenant_fk", "provider_credentials_channel_fk":
			if constraint.ConstraintName == "provider_credentials_channel_fk" {
				return controlplane.ErrChannelNotFound
			}
			return controlplane.ErrTenantNotFound
		case "provider_credentials_one_active_per_channel":
			return controlplane.ErrCredentialConflict
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func translateClientKeyConfigWriteError(err error, operation string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrTenantNotFound
	}
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) {
		switch constraint.ConstraintName {
		case "client_keys_tenant_fk":
			return controlplane.ErrTenantNotFound
		case "client_key_model_grants_client_fk", "client_key_model_grants_model_fk":
			return controlplane.ErrClientKeyModelNotFound
		case "client_keys_key_prefix_key":
			return controlplane.ErrClientKeyConflict
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func translateModelConfigWriteError(err error, operation string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrPublicModelNotFound
	}
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) {
		switch constraint.ConstraintName {
		case "public_models_tenant_fk":
			return controlplane.ErrTenantNotFound
		case "public_models_tenant_id_public_id_key", "public_models_live_name_idx":
			return controlplane.ErrPublicModelConflict
		case "model_revisions_public_model_fk":
			return controlplane.ErrPublicModelNotFound
		case "model_revisions_tenant_id_public_model_id_revision_key", "model_revisions_tenant_id_public_model_id_id_key":
			return controlplane.ErrModelRevisionConflict
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

func translateRouteConfigWriteError(err error, operation string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrModelRevisionNotFound
	}
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) {
		switch constraint.ConstraintName {
		case "model_revision_routes_v2_revision_fk":
			return controlplane.ErrModelRevisionNotFound
		case "model_revision_routes_v2_channel_fk":
			return controlplane.ErrChannelNotFound
		case "model_revision_routes_v2_pkey":
			return controlplane.ErrRouteConflict
		}
		// Protocol-template validation is intentionally a database trigger so
		// it cannot be bypassed by another operator client. Surface its safe
		// configuration failure as a 400 instead of an opaque 500.
		message := strings.ToLower(constraint.Message)
		// The trigger also performs the parent lookup for Route Candidates.
		// When that lookup misses, preserve the same typed error as the
		// foreign-key path instead of collapsing it into a generic argument
		// error. This matters for callers that need to distinguish a stale
		// Channel identity from an invalid template configuration.
		if strings.Contains(message, "missing channel") {
			return controlplane.ErrChannelNotFound
		}
		if strings.Contains(message, "model revision route") || strings.Contains(message, "protocol template") || strings.Contains(message, "channel") {
			return fmt.Errorf("%w: %s", controlplane.ErrInvalidArgument, constraint.Message)
		}
	}
	return fmt.Errorf("%s: %w", operation, err)
}

var _ controlplane.ProviderConfigStore = (*OperatorRepository)(nil)
var _ controlplane.ModelConfigStore = (*OperatorRepository)(nil)
var _ controlplane.RouteConfigStore = (*OperatorRepository)(nil)
var _ controlplane.ClientKeyConfigStore = (*OperatorRepository)(nil)
