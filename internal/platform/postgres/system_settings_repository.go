package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	providersecrets "github.com/yukkcat/media2api/internal/provider/secrets"
)

const (
	systemOutboundProxyAssociatedData = "media2api:system-settings:outbound-proxy"
	storageProfileAssociatedData      = "media2api:system-storage-profile:"
)

// SystemSettingsRepository persists the singleton platform configuration. The
// small cache keeps the image request hot path from issuing one PostgreSQL
// read per request while still allowing an Operator edit to propagate quickly
// between API replicas.
type SystemSettingsRepository struct {
	pool       *pgxpool.Pool
	queries    *postgresdb.Queries
	keyring    *providersecrets.Keyring
	keyVersion string

	mu          sync.RWMutex
	cached      *controlplane.SystemSettingsRuntime
	cacheUntil  time.Time
	cachePeriod time.Duration
}

func NewSystemSettingsRepository(pool *pgxpool.Pool, keyring *providersecrets.Keyring, keyVersion string) (*SystemSettingsRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	keyVersion = strings.TrimSpace(keyVersion)
	if keyVersion == "" {
		return nil, fmt.Errorf("System Settings key version is required")
	}
	return &SystemSettingsRepository{
		pool: pool, queries: postgresdb.New(pool), keyring: keyring, keyVersion: keyVersion,
		cachePeriod: 5 * time.Second,
	}, nil
}

func (repository *SystemSettingsRepository) GetSystemSettings(ctx context.Context) (controlplane.SystemSettingsRuntime, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.SystemSettingsRuntime{}, controlplane.ErrSystemSettingsUnavailable
	}
	now := time.Now()
	repository.mu.RLock()
	if repository.cached != nil && now.Before(repository.cacheUntil) {
		value := cloneSystemSettingsRuntime(*repository.cached)
		repository.mu.RUnlock()
		return value, nil
	}
	repository.mu.RUnlock()
	tx, err := repository.queriesDBBegin(ctx)
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("begin system settings read: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	queries := postgresdb.New(tx)
	row, err := queries.GetSystemSettings(ctx)
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("read system settings: %w", err)
	}
	value, err := repository.decode(systemSettingsRecordFromGet(row))
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, err
	}
	if err := repository.loadStorageProfiles(ctx, tx, &value); err != nil {
		return controlplane.SystemSettingsRuntime{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("commit system settings read: %w", err)
	}
	repository.setCache(value, now.Add(repository.cachePeriod))
	return value, nil
}

func (repository *SystemSettingsRepository) SaveSystemSettings(ctx context.Context, request controlplane.SystemSettingsUpdate) (controlplane.SystemSettingsRuntime, error) {
	if repository == nil || repository.queries == nil {
		return controlplane.SystemSettingsRuntime{}, controlplane.ErrSystemSettingsUnavailable
	}
	if request.DefaultStorageProfileID == controlplane.EnvironmentStorageProfileID {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("%w: the environment storage profile is reserved", controlplane.ErrInvalidArgument)
	}
	proxyEnvelope, proxyVersion, proxySet, err := repository.sealOutboundProxy(request.OutboundProxyURL)
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, err
	}
	tx, err := repository.queriesDBBegin(ctx)
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("begin system settings update: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var profileUpdates []controlplane.StorageProfileUpdate
	profilesProvided := request.StorageProfiles != nil
	if profilesProvided {
		profileUpdates, err = repository.saveStorageProfiles(ctx, tx, *request.StorageProfiles)
		if err != nil {
			return controlplane.SystemSettingsRuntime{}, err
		}
	}
	var defaultProfileID *string
	if request.DefaultStorageProfileID != "" {
		id := request.DefaultStorageProfileID
		defaultProfileID = &id
	}
	queries := postgresdb.New(tx)
	var hours *int32
	if request.OutputRetentionHours != nil {
		value := int32(*request.OutputRetentionHours)
		hours = &value
	}
	row, err := queries.UpdateSystemSettings(ctx, postgresdb.UpdateSystemSettingsParams{
		OutputSaveMode: request.OutputSaveMode, OutputRetentionHours: hours,
		StorageMode: request.StorageMode, ImagesEndpointProtocol: request.ImagesEndpointProtocol, ResponseDeliveryPolicy: request.ResponseDeliveryPolicy,
		DefaultStorageProfileID:     defaultProfileID,
		DefaultOutputFormat:         request.DefaultOutputFormat,
		ImageCountMode:              request.ImageCountMode,
		DefaultImageCount:           int32(request.DefaultImageCount),
		MaxImageCount:               int32(request.MaxImageCount),
		LocalCountLimit:             int32(request.LocalCountLimit),
		LocalCountOverflowMode:      request.LocalCountOverflowMode,
		OutputFormatMode:            request.OutputFormatMode,
		ResponseFormatMode:          request.ResponseFormatMode,
		UploadTimeoutSeconds:        int32(request.UploadTimeoutSeconds),
		UpstreamTimeoutSeconds:      int32(request.UpstreamTimeoutSeconds),
		InputDownloadTimeoutSeconds: int32(request.InputDownloadTimeoutSeconds),
		SyncWaitTimeoutSeconds:      int32(request.SyncWaitTimeoutSeconds),
		ArtifactUrlTtlSeconds:       int32(request.ArtifactURLTTLSeconds),
		LocalPublicEndpoint:         request.LocalPublicEndpoint,
		OutboundProxySet:            proxySet, OutboundProxyUrlEnvelope: proxyEnvelope, OutboundProxyUrlVersion: proxyVersion,
		RetryEnabled: request.RetryEnabled, RetryStatusCodes: request.RetryStatusCodes, RetryMaxRetries: int32(request.RetryMaxRetries),
		RetryRoutePreference: request.RetryRoutePreference, CooldownEnabled: request.CooldownEnabled,
		CooldownStatusCodes: request.CooldownStatusCodes, CooldownSeconds: int32(request.CooldownSeconds),
		ExpectedVersion: request.ExpectedVersion,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return controlplane.SystemSettingsRuntime{}, controlplane.ErrSystemSettingsConflict
		}
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("save system settings: %w", err)
	}
	if profilesProvided {
		if err := repository.deleteStorageProfiles(ctx, tx, profileUpdates); err != nil {
			return controlplane.SystemSettingsRuntime{}, err
		}
	}
	value, err := repository.decode(systemSettingsRecordFromUpdate(row))
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, err
	}
	if err := repository.loadStorageProfiles(ctx, tx, &value); err != nil {
		return controlplane.SystemSettingsRuntime{}, err
	}
	if request.StorageMode == controlplane.StorageModeProfile {
		for _, profile := range value.StorageProfilesRuntime {
			if profile.ID != request.DefaultStorageProfileID {
				continue
			}
			if strings.TrimSpace(profile.AccessKey) == "" || strings.TrimSpace(profile.SecretKey) == "" {
				return controlplane.SystemSettingsRuntime{}, fmt.Errorf("%w: selected storage profile requires both access and secret keys", controlplane.ErrInvalidArgument)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		if errors.Is(err, pgx.ErrTxClosed) {
			return controlplane.SystemSettingsRuntime{}, err
		}
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("commit system settings: %w", err)
	}
	repository.setCache(value, time.Now().Add(repository.cachePeriod))
	return cloneSystemSettingsRuntime(value), nil
}

func cloneSystemSettingsRuntime(value controlplane.SystemSettingsRuntime) controlplane.SystemSettingsRuntime {
	value.StorageProfiles = append([]controlplane.StorageProfile(nil), value.StorageProfiles...)
	value.StorageProfilesRuntime = append([]controlplane.StorageProfileRuntime(nil), value.StorageProfilesRuntime...)
	return value
}

func (repository *SystemSettingsRepository) queriesDBBegin(ctx context.Context) (pgx.Tx, error) {
	if repository == nil || repository.pool == nil {
		return nil, controlplane.ErrSystemSettingsUnavailable
	}
	return repository.pool.Begin(ctx)
}

type storageProfileRecord struct {
	id             string
	name           string
	provider       string
	endpoint       string
	publicEndpoint string
	bucket         string
	region         string
	secure         bool
	pathStyle      bool
	accessEnvelope []byte
	accessVersion  pgtype.Text
	secretEnvelope []byte
	secretVersion  pgtype.Text
	inUse          bool
}

func (repository *SystemSettingsRepository) readStorageProfiles(ctx context.Context, tx pgx.Tx) ([]storageProfileRecord, error) {
	rows, err := tx.Query(ctx, `
SELECT profile.id, profile.name, profile.provider, profile.endpoint, profile.public_endpoint,
       profile.bucket, profile.region, profile.secure, profile.path_style,
       profile.access_key_envelope, profile.access_key_version,
       profile.secret_key_envelope, profile.secret_key_version,
       EXISTS (SELECT 1 FROM artifacts WHERE storage_profile_id = profile.id)
         OR EXISTS (SELECT 1 FROM attempts WHERE storage_profile_id = profile.id)
         OR EXISTS (SELECT 1 FROM channels WHERE output_storage_profile_id = profile.id) AS in_use
FROM object_store_profiles AS profile
ORDER BY profile.created_at, profile.id`)
	if err != nil {
		return nil, fmt.Errorf("read Object Store profiles: %w", err)
	}
	defer rows.Close()
	profiles := make([]storageProfileRecord, 0)
	for rows.Next() {
		var profile storageProfileRecord
		if err := rows.Scan(
			&profile.id, &profile.name, &profile.provider, &profile.endpoint, &profile.publicEndpoint,
			&profile.bucket, &profile.region, &profile.secure, &profile.pathStyle,
			&profile.accessEnvelope, &profile.accessVersion, &profile.secretEnvelope, &profile.secretVersion,
			&profile.inUse,
		); err != nil {
			return nil, fmt.Errorf("scan Object Store profile: %w", err)
		}
		profiles = append(profiles, profile)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate Object Store profiles: %w", err)
	}
	return profiles, nil
}

func (repository *SystemSettingsRepository) loadStorageProfiles(ctx context.Context, tx pgx.Tx, value *controlplane.SystemSettingsRuntime) error {
	profiles, err := repository.readStorageProfiles(ctx, tx)
	if err != nil {
		return err
	}
	value.StorageProfiles = make([]controlplane.StorageProfile, 0, len(profiles))
	value.StorageProfilesRuntime = make([]controlplane.StorageProfileRuntime, 0, len(profiles))
	for _, record := range profiles {
		profile := controlplane.StorageProfile{
			ID: record.id, Name: record.name, Provider: record.provider, Endpoint: record.endpoint,
			PublicEndpoint: record.publicEndpoint, Bucket: record.bucket, Region: record.region,
			Secure: record.secure, PathStyle: record.pathStyle,
			AccessKeyConfigured: len(record.accessEnvelope) > 0, SecretKeyConfigured: len(record.secretEnvelope) > 0,
			InUse: record.inUse,
		}
		runtime := controlplane.StorageProfileRuntime{StorageProfile: profile}
		if len(record.accessEnvelope) > 0 {
			plain, err := repository.openStorageProfileCredential(record.id, record.accessVersion, record.accessEnvelope)
			if err != nil {
				return fmt.Errorf("open Object Store profile access key %q: %w", record.id, err)
			}
			runtime.AccessKey = string(plain)
		}
		if len(record.secretEnvelope) > 0 {
			plain, err := repository.openStorageProfileCredential(record.id, record.secretVersion, record.secretEnvelope)
			if err != nil {
				return fmt.Errorf("open Object Store profile secret key %q: %w", record.id, err)
			}
			runtime.SecretKey = string(plain)
		}
		value.StorageProfiles = append(value.StorageProfiles, profile)
		value.StorageProfilesRuntime = append(value.StorageProfilesRuntime, runtime)
	}
	return nil
}

func (repository *SystemSettingsRepository) saveStorageProfiles(ctx context.Context, tx pgx.Tx, requested []controlplane.StorageProfileUpdate) ([]controlplane.StorageProfileUpdate, error) {
	if _, err := tx.Exec(ctx, `SELECT id FROM object_store_profiles ORDER BY id FOR UPDATE`); err != nil {
		return nil, fmt.Errorf("lock Object Store profiles: %w", err)
	}
	existing, err := repository.readStorageProfiles(ctx, tx)
	if err != nil {
		return nil, err
	}
	existingByID := make(map[string]storageProfileRecord, len(existing))
	for _, profile := range existing {
		existingByID[profile.id] = profile
	}
	updates := append([]controlplane.StorageProfileUpdate(nil), requested...)
	requestedIDs := make(map[string]struct{}, len(updates))
	for index := range updates {
		profile := &updates[index]
		if profile.ID == controlplane.EnvironmentStorageProfileID {
			return nil, fmt.Errorf("%w: the environment storage profile id is reserved", controlplane.ErrInvalidArgument)
		}
		if profile.ID == "" {
			return nil, fmt.Errorf("%w: storage profile id must be supplied by the operator API", controlplane.ErrInvalidArgument)
		}
		if _, exists := requestedIDs[profile.ID]; exists {
			return nil, fmt.Errorf("%w: duplicate storage profile id %q", controlplane.ErrInvalidArgument, profile.ID)
		}
		requestedIDs[profile.ID] = struct{}{}
		current, exists := existingByID[profile.ID]
		if !controlplane.ValidStorageProfileID(profile.ID) {
			return nil, fmt.Errorf("%w: storage profile id is invalid", controlplane.ErrInvalidArgument)
		}
		if exists && current.inUse && storageProfileIdentityChanged(current, *profile) {
			return nil, fmt.Errorf("%w: storage profile %q is in use; provider, endpoint, bucket, region, secure and path-style settings are fixed", controlplane.ErrInvalidArgument, profile.ID)
		}
		accessEnvelope, accessVersion, err := repository.sealStorageProfileCredential(profile.ID, profile.AccessKey)
		if err != nil {
			return nil, err
		}
		secretEnvelope, secretVersion, err := repository.sealStorageProfileCredential(profile.ID, profile.SecretKey)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO object_store_profiles (
    id, name, provider, endpoint, public_endpoint, bucket, region, secure, path_style,
    access_key_envelope, access_key_version, secret_key_envelope, secret_key_version
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
ON CONFLICT (id) DO UPDATE SET
    name = EXCLUDED.name, provider = EXCLUDED.provider, endpoint = EXCLUDED.endpoint,
    public_endpoint = EXCLUDED.public_endpoint, bucket = EXCLUDED.bucket, region = EXCLUDED.region,
    secure = EXCLUDED.secure, path_style = EXCLUDED.path_style,
    access_key_envelope = COALESCE(EXCLUDED.access_key_envelope, object_store_profiles.access_key_envelope),
    access_key_version = COALESCE(EXCLUDED.access_key_version, object_store_profiles.access_key_version),
    secret_key_envelope = COALESCE(EXCLUDED.secret_key_envelope, object_store_profiles.secret_key_envelope),
    secret_key_version = COALESCE(EXCLUDED.secret_key_version, object_store_profiles.secret_key_version),
    updated_at = clock_timestamp()`,
			profile.ID, profile.Name, profile.Provider, profile.Endpoint, profile.PublicEndpoint, profile.Bucket, profile.Region,
			profile.Secure, profile.PathStyle, accessEnvelope, accessVersion, secretEnvelope, secretVersion,
		); err != nil {
			return nil, fmt.Errorf("save Object Store profile %q: %w", profile.ID, err)
		}
	}
	return updates, nil
}

func storageProfileIdentityChanged(current storageProfileRecord, requested controlplane.StorageProfileUpdate) bool {
	return current.provider != requested.Provider || current.endpoint != requested.Endpoint || current.bucket != requested.Bucket ||
		current.region != requested.Region || current.secure != requested.Secure || current.pathStyle != requested.PathStyle
}

func (repository *SystemSettingsRepository) deleteStorageProfiles(ctx context.Context, tx pgx.Tx, requested []controlplane.StorageProfileUpdate) error {
	keep := make([]string, 0, len(requested))
	requestedIDs := make(map[string]struct{}, len(requested))
	for _, profile := range requested {
		keep = append(keep, profile.ID)
		requestedIDs[profile.ID] = struct{}{}
	}
	existing, err := repository.readStorageProfiles(ctx, tx)
	if err != nil {
		return err
	}
	for _, profile := range existing {
		if _, present := requestedIDs[profile.id]; present || !profile.inUse {
			continue
		}
		return fmt.Errorf("%w: storage profile %q is in use and cannot be deleted", controlplane.ErrInvalidArgument, profile.id)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM object_store_profiles WHERE NOT (id = ANY($1::text[]))`, keep); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "foreign key") {
			return fmt.Errorf("%w: a referenced storage profile cannot be deleted", controlplane.ErrInvalidArgument)
		}
		return fmt.Errorf("delete removed Object Store profiles: %w", err)
	}
	return nil
}

func (repository *SystemSettingsRepository) sealStorageProfileCredential(id string, value *string) ([]byte, *string, error) {
	if value == nil {
		return nil, nil, nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil, nil, nil
	}
	if repository.keyring == nil {
		return nil, nil, fmt.Errorf("%w: provider master key is required to save storage credentials", controlplane.ErrSystemSettingsUnavailable)
	}
	version := repository.keyVersion
	envelope, err := repository.keyring.Seal(version, []byte(trimmed), []byte(storageProfileAssociatedData+id))
	if err != nil {
		return nil, nil, fmt.Errorf("seal Object Store profile credential: %w", err)
	}
	return envelope, &version, nil
}

func (repository *SystemSettingsRepository) openStorageProfileCredential(id string, version pgtype.Text, envelope []byte) ([]byte, error) {
	if !version.Valid || strings.TrimSpace(version.String) == "" {
		return nil, fmt.Errorf("key version is missing")
	}
	if repository.keyring == nil {
		return nil, nil
	}
	return repository.keyring.Open(strings.TrimSpace(version.String), envelope, []byte(storageProfileAssociatedData+id))
}

func (repository *SystemSettingsRepository) sealOutboundProxy(value *string) ([]byte, *string, bool, error) {
	if value == nil {
		return nil, nil, false, nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil, nil, true, nil
	}
	if repository.keyring == nil {
		return nil, nil, true, fmt.Errorf("%w: provider master key is required to save outbound proxy credentials", controlplane.ErrSystemSettingsUnavailable)
	}
	envelope, err := repository.keyring.Seal(repository.keyVersion, []byte(trimmed), []byte(systemOutboundProxyAssociatedData))
	if err != nil {
		return nil, nil, true, fmt.Errorf("seal outbound proxy URL: %w", err)
	}
	version := repository.keyVersion
	return envelope, &version, true, nil
}

type systemSettingsRecord = postgresdb.SystemSetting

func systemSettingsRecordFromGet(row postgresdb.GetSystemSettingsRow) systemSettingsRecord {
	return systemSettingsRecord{
		OutputSaveMode: row.OutputSaveMode, OutputRetentionHours: row.OutputRetentionHours,
		ID: row.ID, ConfigVersion: row.ConfigVersion, StorageMode: row.StorageMode, DefaultStorageProfileID: row.DefaultStorageProfileID,
		ImagesEndpointProtocol: row.ImagesEndpointProtocol,
		ResponseDeliveryPolicy: row.ResponseDeliveryPolicy, DefaultOutputFormat: row.DefaultOutputFormat,
		ImageCountMode: row.ImageCountMode, DefaultImageCount: row.DefaultImageCount, MaxImageCount: row.MaxImageCount,
		LocalCountLimit: row.LocalCountLimit, LocalCountOverflowMode: row.LocalCountOverflowMode, OutputFormatMode: row.OutputFormatMode, ResponseFormatMode: row.ResponseFormatMode,
		UploadTimeoutSeconds: row.UploadTimeoutSeconds, UpstreamTimeoutSeconds: row.UpstreamTimeoutSeconds,
		InputDownloadTimeoutSeconds: row.InputDownloadTimeoutSeconds, SyncWaitTimeoutSeconds: row.SyncWaitTimeoutSeconds,
		ArtifactUrlTtlSeconds: row.ArtifactUrlTtlSeconds,
		LocalPublicEndpoint:   row.LocalPublicEndpoint,
		RetryEnabled:          row.RetryEnabled, RetryStatusCodes: row.RetryStatusCodes, RetryMaxRetries: row.RetryMaxRetries,
		RetryRoutePreference: row.RetryRoutePreference, CooldownEnabled: row.CooldownEnabled,
		CooldownStatusCodes: row.CooldownStatusCodes, CooldownSeconds: row.CooldownSeconds,
		OutboundProxyUrlEnvelope: row.OutboundProxyUrlEnvelope, OutboundProxyUrlVersion: row.OutboundProxyUrlVersion,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func systemSettingsRecordFromUpdate(row postgresdb.UpdateSystemSettingsRow) systemSettingsRecord {
	return systemSettingsRecord{
		OutputSaveMode: row.OutputSaveMode, OutputRetentionHours: row.OutputRetentionHours,
		ID: row.ID, ConfigVersion: row.ConfigVersion, StorageMode: row.StorageMode, DefaultStorageProfileID: row.DefaultStorageProfileID,
		ImagesEndpointProtocol: row.ImagesEndpointProtocol,
		ResponseDeliveryPolicy: row.ResponseDeliveryPolicy, DefaultOutputFormat: row.DefaultOutputFormat,
		ImageCountMode: row.ImageCountMode, DefaultImageCount: row.DefaultImageCount, MaxImageCount: row.MaxImageCount,
		LocalCountLimit: row.LocalCountLimit, LocalCountOverflowMode: row.LocalCountOverflowMode, OutputFormatMode: row.OutputFormatMode, ResponseFormatMode: row.ResponseFormatMode,
		UploadTimeoutSeconds: row.UploadTimeoutSeconds, UpstreamTimeoutSeconds: row.UpstreamTimeoutSeconds,
		InputDownloadTimeoutSeconds: row.InputDownloadTimeoutSeconds, SyncWaitTimeoutSeconds: row.SyncWaitTimeoutSeconds,
		ArtifactUrlTtlSeconds: row.ArtifactUrlTtlSeconds,
		LocalPublicEndpoint:   row.LocalPublicEndpoint,
		RetryEnabled:          row.RetryEnabled, RetryStatusCodes: row.RetryStatusCodes, RetryMaxRetries: row.RetryMaxRetries,
		RetryRoutePreference: row.RetryRoutePreference, CooldownEnabled: row.CooldownEnabled,
		CooldownStatusCodes: row.CooldownStatusCodes, CooldownSeconds: row.CooldownSeconds,
		OutboundProxyUrlEnvelope: row.OutboundProxyUrlEnvelope, OutboundProxyUrlVersion: row.OutboundProxyUrlVersion,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func (repository *SystemSettingsRepository) decode(row systemSettingsRecord) (controlplane.SystemSettingsRuntime, error) {
	createdAt, err := requiredTimestamp(row.CreatedAt)
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("decode system settings created_at: %w", err)
	}
	updatedAt, err := requiredTimestamp(row.UpdatedAt)
	if err != nil {
		return controlplane.SystemSettingsRuntime{}, fmt.Errorf("decode system settings updated_at: %w", err)
	}
	value := controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{
		OutputSaveMode: row.OutputSaveMode, OutputRetentionHours: int(row.OutputRetentionHours),
		ConfigVersion: row.ConfigVersion, StorageMode: row.StorageMode,
		ImagesEndpointProtocol: row.ImagesEndpointProtocol,
		ResponseDeliveryPolicy: row.ResponseDeliveryPolicy,
		DefaultOutputFormat:    row.DefaultOutputFormat, ImageCountMode: row.ImageCountMode,
		DefaultImageCount: int(row.DefaultImageCount), MaxImageCount: int(row.MaxImageCount), LocalCountLimit: int(row.LocalCountLimit),
		LocalCountOverflowMode: row.LocalCountOverflowMode,
		OutputFormatMode:       row.OutputFormatMode, ResponseFormatMode: row.ResponseFormatMode,
		UploadTimeoutSeconds:        int(row.UploadTimeoutSeconds),
		UpstreamTimeoutSeconds:      int(row.UpstreamTimeoutSeconds),
		InputDownloadTimeoutSeconds: int(row.InputDownloadTimeoutSeconds),
		SyncWaitTimeoutSeconds:      int(row.SyncWaitTimeoutSeconds),
		ArtifactURLTTLSeconds:       int(row.ArtifactUrlTtlSeconds),
		LocalPublicEndpoint:         row.LocalPublicEndpoint, DefaultStorageProfileID: stringValue(row.DefaultStorageProfileID),
		RetryEnabled: row.RetryEnabled, RetryStatusCodes: row.RetryStatusCodes, RetryMaxRetries: int(row.RetryMaxRetries),
		RetryRoutePreference: row.RetryRoutePreference, CooldownEnabled: row.CooldownEnabled,
		CooldownStatusCodes: row.CooldownStatusCodes, CooldownSeconds: int(row.CooldownSeconds),
		OutboundProxyConfigured: len(row.OutboundProxyUrlEnvelope) > 0,
		CreatedAt:               createdAt, UpdatedAt: updatedAt,
	}}
	if len(row.OutboundProxyUrlEnvelope) > 0 {
		if row.OutboundProxyUrlVersion == nil || strings.TrimSpace(*row.OutboundProxyUrlVersion) == "" {
			return controlplane.SystemSettingsRuntime{}, fmt.Errorf("system settings outbound proxy version is missing")
		}
		if repository.keyring != nil {
			plain, err := repository.keyring.Open(strings.TrimSpace(*row.OutboundProxyUrlVersion), row.OutboundProxyUrlEnvelope, []byte(systemOutboundProxyAssociatedData))
			if err != nil {
				return controlplane.SystemSettingsRuntime{}, fmt.Errorf("open outbound proxy URL: %w", err)
			}
			value.OutboundProxyURL = string(plain)
		}
	}
	return value, nil
}

func (repository *SystemSettingsRepository) setCache(value controlplane.SystemSettingsRuntime, until time.Time) {
	repository.mu.Lock()
	copyOfValue := cloneSystemSettingsRuntime(value)
	repository.cached = &copyOfValue
	repository.cacheUntil = until
	repository.mu.Unlock()
}

var _ controlplane.SystemSettingsStore = (*SystemSettingsRepository)(nil)
