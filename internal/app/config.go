package app

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/operatorhttp"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
	"github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/scheduling"
)

const (
	defaultHTTPAddress                      = ":8080"
	defaultRole                             = "all"
	defaultShutdown                         = 10 * time.Second
	defaultLogLevel                         = "info"
	defaultOperatorMaxInFlight              = int32(32)
	defaultOperatorUsageImageStagingBytes   = int64(256 << 20)
	defaultIngressSessionTTL                = 30 * time.Minute
	defaultInputRetention                   = 24 * time.Hour
	defaultNativeSyncWaitTimeout            = 6 * time.Minute
	defaultNativeSyncPollMin                = 250 * time.Millisecond
	defaultNativeSyncPollMax                = 2 * time.Second
	defaultClientTemplateRefreshInterval    = 30 * time.Second
	defaultClientTemplateRefreshTimeout     = 5 * time.Second
	defaultProviderTemplateRefreshInterval  = 30 * time.Second
	defaultProviderTemplateRefreshTimeout   = 5 * time.Second
	defaultDBMaxConns                       = int32(20)
	defaultDBMinConns                       = int32(2)
	defaultDBConnect                        = 5 * time.Second
	defaultRedisPoolSize                    = int32(16)
	defaultRedisMinIdle                     = int32(2)
	defaultRedisConnect                     = 5 * time.Second
	defaultRedisOperation                   = 2 * time.Second
	defaultSchedulerDomain                  = "m2a:{img:000}"
	defaultOutboxBatch                      = int32(128)
	defaultRebuildBatch                     = int32(256)
	defaultSchedulerPoll                    = 250 * time.Millisecond
	defaultOutboxLease                      = 30 * time.Second
	defaultOutboxAttempts                   = int32(20)
	defaultOutboxMinBackoff                 = 250 * time.Millisecond
	defaultOutboxMaxBackoff                 = 30 * time.Second
	defaultReconcilerBatch                  = int32(32)
	defaultReconcilerConcurrency            = int32(8)
	defaultReconcilerLease                  = 50 * time.Second
	defaultReconcilerOperation              = 5 * time.Second
	defaultReconcilerPoll                   = 500 * time.Millisecond
	defaultReconcilerMinBackoff             = time.Second
	defaultReconcilerMaxBackoff             = time.Minute
	defaultFinalizationRepairBatch          = int32(32)
	defaultFinalizationRepairConcurrency    = int32(8)
	defaultFinalizationRepairLease          = 50 * time.Second
	defaultFinalizationRepairOperation      = 5 * time.Second
	defaultFinalizationRepairPoll           = 500 * time.Millisecond
	defaultFinalizationRepairMinBackoff     = time.Second
	defaultFinalizationRepairMaxBackoff     = time.Minute
	defaultFinalizationRepairDiscoveryGrace = time.Minute
	defaultArtifactCleanupBatch             = int32(32)
	defaultArtifactCleanupConcurrency       = int32(8)
	defaultArtifactCleanupLease             = 2 * time.Minute
	defaultArtifactCleanupOperation         = 5 * time.Second
	defaultArtifactCleanupPoll              = 30 * time.Second
	defaultArtifactCleanupMinBackoff        = 5 * time.Second
	defaultArtifactCleanupMaxBackoff        = 10 * time.Minute
	defaultArtifactCleanupDiscoveryGrace    = 10 * time.Minute
	defaultWorkerReservePoll                = 250 * time.Millisecond
	defaultWorkerActionLease                = 30 * time.Second
	defaultWorkerLeaseRenew                 = 10 * time.Second
	defaultWorkerActionTimeout              = 330 * time.Second
	defaultInputPreparationTimeout          = 2 * time.Minute
	defaultWorkerRetryDelay                 = time.Second
	defaultArtifactMaxBytes                 = int64(64 << 20)
	defaultBase64ArtifactBytes              = int64(50 << 20)
	defaultBase64TotalBytes                 = int64(128 << 20)
	defaultBase64InFlightBytes              = int64(192 << 20)
	defaultArtifactURLTTL                   = 15 * time.Minute
	defaultObjectStoreDriver                = "local"
	defaultObjectStoreRoot                  = "./data/media2api-objects"
	defaultObjectStorePathStyle             = true
	defaultProviderHTTPTimeout              = 5 * time.Minute
	defaultProviderMaxRequest               = int64(192 << 20)
	defaultProviderMaxResponse              = int64(64 << 20)
	defaultProviderKeyVersion               = "v1"
	defaultWebhookBatch                     = int32(64)
	defaultWebhookConcurrency               = int32(16)
	defaultWebhookLease                     = 5 * time.Minute
	defaultWebhookOperation                 = 20 * time.Second
	defaultWebhookHTTP                      = 15 * time.Second
	defaultWebhookPoll                      = 500 * time.Millisecond
	defaultWebhookMinBackoff                = time.Second
	defaultWebhookMaxBackoff                = 5 * time.Minute
	defaultWebhookAttempts                  = int32(20)
	defaultWebhookMaxResponse               = int64(1 << 20)
	defaultWebhookRequireHTTPS              = true
	envRole                                 = "MEDIA2API_ROLE"
	envHTTPAddress                          = "MEDIA2API_HTTP_ADDR"
	envShutdownTimeout                      = "MEDIA2API_SHUTDOWN_TIMEOUT"
	envLogLevel                             = "MEDIA2API_LOG_LEVEL"
	envOperatorToken                        = "MEDIA2API_OPERATOR_TOKEN"
	envOperatorMaxInFlight                  = "MEDIA2API_OPERATOR_MAX_IN_FLIGHT"
	envOperatorUsageImageStagingBytes       = "MEDIA2API_OPERATOR_USAGE_IMAGE_STAGING_MAX_BYTES"
	envIngressSessionTTL                    = "MEDIA2API_INGRESS_SESSION_TTL"
	envInputArtifactRetention               = "MEDIA2API_INPUT_ARTIFACT_RETENTION"
	envNativeSyncWaitTimeout                = "MEDIA2API_NATIVE_SYNC_WAIT_TIMEOUT"
	envNativeSyncPollMin                    = "MEDIA2API_NATIVE_SYNC_POLL_MIN_INTERVAL"
	envNativeSyncPollMax                    = "MEDIA2API_NATIVE_SYNC_POLL_MAX_INTERVAL"
	envClientTemplateRefreshInterval        = "MEDIA2API_CLIENT_TEMPLATE_REFRESH_INTERVAL"
	envClientTemplateRefreshTimeout         = "MEDIA2API_CLIENT_TEMPLATE_REFRESH_TIMEOUT"
	envProviderTemplateRefreshInterval      = "MEDIA2API_PROVIDER_TEMPLATE_REFRESH_INTERVAL"
	envProviderTemplateRefreshTimeout       = "MEDIA2API_PROVIDER_TEMPLATE_REFRESH_TIMEOUT"
	envDatabaseURL                          = "DATABASE_URL"
	envDBMaxConns                           = "MEDIA2API_DATABASE_MAX_CONNS"
	envDBMinConns                           = "MEDIA2API_DATABASE_MIN_CONNS"
	envDBConnect                            = "MEDIA2API_DATABASE_CONNECT_TIMEOUT"
	envClientKeyPepper                      = "MEDIA2API_CLIENT_KEY_PEPPER"
	envRedisURL                             = "REDIS_URL"
	envRedisPoolSize                        = "MEDIA2API_REDIS_POOL_SIZE"
	envRedisMinIdle                         = "MEDIA2API_REDIS_MIN_IDLE_CONNS"
	envRedisConnect                         = "MEDIA2API_REDIS_CONNECT_TIMEOUT"
	envRedisOperation                       = "MEDIA2API_REDIS_OPERATION_TIMEOUT"
	envSchedulerDomain                      = "MEDIA2API_SCHEDULER_DOMAIN"
	envOutboxBatch                          = "MEDIA2API_SCHEDULER_OUTBOX_BATCH_SIZE"
	envRebuildBatch                         = "MEDIA2API_SCHEDULER_REBUILD_BATCH_SIZE"
	envSchedulerPoll                        = "MEDIA2API_SCHEDULER_POLL_INTERVAL"
	envOutboxLease                          = "MEDIA2API_SCHEDULER_OUTBOX_LEASE"
	envOutboxAttempts                       = "MEDIA2API_SCHEDULER_MAX_DELIVERY_ATTEMPTS"
	envOutboxMinBackoff                     = "MEDIA2API_SCHEDULER_MIN_RETRY_BACKOFF"
	envOutboxMaxBackoff                     = "MEDIA2API_SCHEDULER_MAX_RETRY_BACKOFF"
	envReconcilerBatch                      = "MEDIA2API_RECONCILER_BATCH_SIZE"
	envReconcilerConcurrency                = "MEDIA2API_RECONCILER_CONCURRENCY"
	envReconcilerLease                      = "MEDIA2API_RECONCILER_LEASE"
	envReconcilerOperation                  = "MEDIA2API_RECONCILER_OPERATION_TIMEOUT"
	envReconcilerPoll                       = "MEDIA2API_RECONCILER_POLL_INTERVAL"
	envReconcilerMinBackoff                 = "MEDIA2API_RECONCILER_MIN_RETRY_BACKOFF"
	envReconcilerMaxBackoff                 = "MEDIA2API_RECONCILER_MAX_RETRY_BACKOFF"
	envFinalizationRepairBatch              = "MEDIA2API_FINALIZATION_REPAIR_BATCH_SIZE"
	envFinalizationRepairConcurrency        = "MEDIA2API_FINALIZATION_REPAIR_CONCURRENCY"
	envFinalizationRepairLease              = "MEDIA2API_FINALIZATION_REPAIR_LEASE"
	envFinalizationRepairOperation          = "MEDIA2API_FINALIZATION_REPAIR_OPERATION_TIMEOUT"
	envFinalizationRepairPoll               = "MEDIA2API_FINALIZATION_REPAIR_POLL_INTERVAL"
	envFinalizationRepairMinBackoff         = "MEDIA2API_FINALIZATION_REPAIR_MIN_RETRY_BACKOFF"
	envFinalizationRepairMaxBackoff         = "MEDIA2API_FINALIZATION_REPAIR_MAX_RETRY_BACKOFF"
	envFinalizationRepairDiscoveryGrace     = "MEDIA2API_FINALIZATION_REPAIR_DISCOVERY_GRACE"
	envArtifactCleanupBatch                 = "MEDIA2API_ARTIFACT_CLEANUP_BATCH_SIZE"
	envArtifactCleanupConcurrency           = "MEDIA2API_ARTIFACT_CLEANUP_CONCURRENCY"
	envArtifactCleanupLease                 = "MEDIA2API_ARTIFACT_CLEANUP_LEASE"
	envArtifactCleanupOperation             = "MEDIA2API_ARTIFACT_CLEANUP_OPERATION_TIMEOUT"
	envArtifactCleanupPoll                  = "MEDIA2API_ARTIFACT_CLEANUP_POLL_INTERVAL"
	envArtifactCleanupMinBackoff            = "MEDIA2API_ARTIFACT_CLEANUP_MIN_RETRY_BACKOFF"
	envArtifactCleanupMaxBackoff            = "MEDIA2API_ARTIFACT_CLEANUP_MAX_RETRY_BACKOFF"
	envArtifactCleanupDiscoveryGrace        = "MEDIA2API_ARTIFACT_CLEANUP_DISCOVERY_GRACE"
	envWorkerReservePoll                    = "MEDIA2API_WORKER_RESERVE_POLL_INTERVAL"
	envWorkerActionLease                    = "MEDIA2API_WORKER_ACTION_LEASE"
	envWorkerLeaseRenew                     = "MEDIA2API_WORKER_LEASE_RENEW_INTERVAL"
	envWorkerActionTimeout                  = "MEDIA2API_WORKER_ACTION_TIMEOUT"
	envInputPreparationTimeout              = "MEDIA2API_INPUT_PREPARATION_TIMEOUT"
	envWorkerRetryDelay                     = "MEDIA2API_WORKER_RETRY_DELAY"
	envArtifactMaxBytes                     = "MEDIA2API_ARTIFACT_MAX_BYTES"
	envBase64ArtifactMaxBytes               = "MEDIA2API_BASE64_ARTIFACT_MAX_BYTES"
	envBase64TotalMaxBytes                  = "MEDIA2API_BASE64_TOTAL_MAX_BYTES"
	envBase64InFlightMaxBytes               = "MEDIA2API_BASE64_IN_FLIGHT_MAX_BYTES"
	envArtifactURLTTL                       = "MEDIA2API_ARTIFACT_URL_TTL"
	envObjectStoreDriver                    = "MEDIA2API_OBJECT_STORE_DRIVER"
	envObjectStoreRoot                      = "MEDIA2API_OBJECT_STORE_ROOT"
	envObjectStoreEndpoint                  = "OBJECT_STORE_ENDPOINT"
	envObjectStorePublicEndpoint            = "OBJECT_STORE_PUBLIC_ENDPOINT"
	envObjectStoreBucket                    = "OBJECT_STORE_BUCKET"
	envObjectStoreAccessKey                 = "OBJECT_STORE_ACCESS_KEY"
	envObjectStoreSecretKey                 = "OBJECT_STORE_SECRET_KEY"
	envObjectStoreSessionToken              = "OBJECT_STORE_SESSION_TOKEN"
	envObjectStoreRegion                    = "OBJECT_STORE_REGION"
	envObjectStoreSecure                    = "OBJECT_STORE_SECURE"
	envObjectStorePathStyle                 = "OBJECT_STORE_PATH_STYLE"
	envProviderMasterKey                    = "MEDIA2API_PROVIDER_MASTER_KEY"
	envProviderKeyVersion                   = "MEDIA2API_PROVIDER_KEY_VERSION"
	envProviderHTTPTimeout                  = "MEDIA2API_PROVIDER_HTTP_TIMEOUT"
	envProviderMaxRequestBytes              = "MEDIA2API_PROVIDER_MAX_REQUEST_BYTES"
	envProviderMaxResponseBytes             = "MEDIA2API_PROVIDER_MAX_RESPONSE_BYTES"
	envWebhookBatch                         = "MEDIA2API_WEBHOOK_BATCH_SIZE"
	envWebhookConcurrency                   = "MEDIA2API_WEBHOOK_CONCURRENCY"
	envWebhookLease                         = "MEDIA2API_WEBHOOK_LEASE"
	envWebhookOperation                     = "MEDIA2API_WEBHOOK_OPERATION_TIMEOUT"
	envWebhookHTTP                          = "MEDIA2API_WEBHOOK_HTTP_TIMEOUT"
	envWebhookPoll                          = "MEDIA2API_WEBHOOK_POLL_INTERVAL"
	envWebhookMinBackoff                    = "MEDIA2API_WEBHOOK_MIN_RETRY_BACKOFF"
	envWebhookMaxBackoff                    = "MEDIA2API_WEBHOOK_MAX_RETRY_BACKOFF"
	envWebhookAttempts                      = "MEDIA2API_WEBHOOK_MAX_ATTEMPTS"
	envWebhookMaxResponse                   = "MEDIA2API_WEBHOOK_MAX_RESPONSE_BYTES"
	envWebhookRequireHTTPS                  = "MEDIA2API_WEBHOOK_REQUIRE_HTTPS"
)

type Config struct {
	Role                                  Role
	HTTPAddress                           string
	ShutdownTimeout                       time.Duration
	LogLevel                              slog.Level
	OperatorToken                         string
	OperatorMaxInFlight                   int
	OperatorUsageImageStagingMaxBytes     int64
	IngressSessionTTL                     time.Duration
	InputArtifactRetention                time.Duration
	NativeSyncWaitTimeout                 time.Duration
	NativeSyncPollMinInterval             time.Duration
	NativeSyncPollMaxInterval             time.Duration
	ClientTemplateRefreshInterval         time.Duration
	ClientTemplateRefreshTimeout          time.Duration
	ProviderTemplateRefreshInterval       time.Duration
	ProviderTemplateRefreshTimeout        time.Duration
	DatabaseURL                           string
	DatabaseMaxConnections                int32
	DatabaseMinConnections                int32
	DatabaseConnectTimeout                time.Duration
	ClientKeyPepper                       []byte
	RedisURL                              string
	RedisPoolSize                         int
	RedisMinIdleConnections               int
	RedisConnectTimeout                   time.Duration
	RedisOperationTimeout                 time.Duration
	SchedulerDomain                       string
	SchedulerOutboxBatchSize              int
	SchedulerRebuildBatchSize             int
	SchedulerPollInterval                 time.Duration
	SchedulerOutboxLease                  time.Duration
	SchedulerMaxDeliveryAttempts          int
	SchedulerMinimumRetryBackoff          time.Duration
	SchedulerMaximumRetryBackoff          time.Duration
	ReconcilerBatchSize                   int
	ReconcilerConcurrency                 int
	ReconcilerLease                       time.Duration
	ReconcilerOperationTimeout            time.Duration
	ReconcilerPollInterval                time.Duration
	ReconcilerMinimumRetryBackoff         time.Duration
	ReconcilerMaximumRetryBackoff         time.Duration
	FinalizationRepairBatchSize           int
	FinalizationRepairConcurrency         int
	FinalizationRepairLease               time.Duration
	FinalizationRepairOperationTimeout    time.Duration
	FinalizationRepairPollInterval        time.Duration
	FinalizationRepairMinimumRetryBackoff time.Duration
	FinalizationRepairMaximumRetryBackoff time.Duration
	FinalizationRepairDiscoveryGrace      time.Duration
	ArtifactCleanupBatchSize              int
	ArtifactCleanupConcurrency            int
	ArtifactCleanupLease                  time.Duration
	ArtifactCleanupOperationTimeout       time.Duration
	ArtifactCleanupPollInterval           time.Duration
	ArtifactCleanupMinimumRetryBackoff    time.Duration
	ArtifactCleanupMaximumRetryBackoff    time.Duration
	ArtifactCleanupDiscoveryGrace         time.Duration
	WorkerReservePollInterval             time.Duration
	WorkerActionLease                     time.Duration
	WorkerLeaseRenewInterval              time.Duration
	WorkerActionTimeout                   time.Duration
	InputPreparationTimeout               time.Duration
	WorkerRetryDelay                      time.Duration
	ArtifactMaxObjectBytes                int64
	Base64ArtifactMaxBytes                int64
	Base64TotalMaxBytes                   int64
	Base64InFlightMaxBytes                int64
	ArtifactURLTTL                        time.Duration
	ObjectStoreDriver                     string
	ObjectStoreRoot                       string
	ObjectStoreEndpoint                   string
	ObjectStorePublicEndpoint             string
	ObjectStoreBucket                     string
	ObjectStoreAccessKey                  string
	ObjectStoreSecretKey                  string
	ObjectStoreSessionToken               string
	ObjectStoreRegion                     string
	ObjectStoreSecure                     bool
	ObjectStorePathStyle                  bool
	ProviderMasterKey                     []byte
	ProviderKeyVersion                    string
	ProviderHTTPTimeout                   time.Duration
	ProviderMaxRequestBytes               int64
	ProviderMaxResponseBytes              int64
	WebhookBatchSize                      int
	WebhookConcurrency                    int
	WebhookLease                          time.Duration
	WebhookOperationTimeout               time.Duration
	WebhookHTTPTimeout                    time.Duration
	WebhookPollInterval                   time.Duration
	WebhookMinimumRetryBackoff            time.Duration
	WebhookMaximumRetryBackoff            time.Duration
	WebhookMaxAttempts                    int
	WebhookMaxResponseBytes               int64
	WebhookRequireHTTPS                   bool
}

type envLookup func(string) (string, bool)

func LoadConfig(args []string, lookup envLookup) (Config, error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}

	roleDefault := envOrDefault(lookup, envRole, defaultRole)
	addressDefault := envOrDefault(lookup, envHTTPAddress, defaultHTTPAddress)
	shutdownDefault, err := durationEnvOrDefault(lookup, envShutdownTimeout, defaultShutdown)
	if err != nil {
		return Config{}, err
	}
	logLevelDefault := envOrDefault(lookup, envLogLevel, defaultLogLevel)
	operatorMaxInFlight, err := int32EnvOrDefault(lookup, envOperatorMaxInFlight, defaultOperatorMaxInFlight)
	if err != nil {
		return Config{}, err
	}
	operatorUsageImageStagingBytes, err := int64EnvOrDefault(lookup, envOperatorUsageImageStagingBytes, defaultOperatorUsageImageStagingBytes)
	if err != nil {
		return Config{}, err
	}
	operatorToken := envOrDefault(lookup, envOperatorToken, "")
	ingressSessionTTL, err := durationEnvOrDefault(lookup, envIngressSessionTTL, defaultIngressSessionTTL)
	if err != nil {
		return Config{}, err
	}
	inputArtifactRetention, err := durationEnvOrDefault(lookup, envInputArtifactRetention, defaultInputRetention)
	if err != nil {
		return Config{}, err
	}
	nativeSyncWaitTimeout, err := durationEnvOrDefault(lookup, envNativeSyncWaitTimeout, defaultNativeSyncWaitTimeout)
	if err != nil {
		return Config{}, err
	}
	nativeSyncPollMin, err := durationEnvOrDefault(lookup, envNativeSyncPollMin, defaultNativeSyncPollMin)
	if err != nil {
		return Config{}, err
	}
	nativeSyncPollMax, err := durationEnvOrDefault(lookup, envNativeSyncPollMax, defaultNativeSyncPollMax)
	if err != nil {
		return Config{}, err
	}
	clientTemplateRefreshInterval, err := durationEnvOrDefault(lookup, envClientTemplateRefreshInterval, defaultClientTemplateRefreshInterval)
	if err != nil {
		return Config{}, err
	}
	clientTemplateRefreshTimeout, err := durationEnvOrDefault(lookup, envClientTemplateRefreshTimeout, defaultClientTemplateRefreshTimeout)
	if err != nil {
		return Config{}, err
	}
	providerTemplateRefreshInterval, err := durationEnvOrDefault(lookup, envProviderTemplateRefreshInterval, defaultProviderTemplateRefreshInterval)
	if err != nil {
		return Config{}, err
	}
	providerTemplateRefreshTimeout, err := durationEnvOrDefault(lookup, envProviderTemplateRefreshTimeout, defaultProviderTemplateRefreshTimeout)
	if err != nil {
		return Config{}, err
	}
	databaseMaxConnections, err := int32EnvOrDefault(lookup, envDBMaxConns, defaultDBMaxConns)
	if err != nil {
		return Config{}, err
	}
	databaseMinConnections, err := int32EnvOrDefault(lookup, envDBMinConns, defaultDBMinConns)
	if err != nil {
		return Config{}, err
	}
	databaseConnectTimeout, err := durationEnvOrDefault(lookup, envDBConnect, defaultDBConnect)
	if err != nil {
		return Config{}, err
	}
	clientKeyPepper, err := optionalBase64Secret(lookup, envClientKeyPepper)
	if err != nil {
		return Config{}, err
	}
	providerMasterKey, err := optionalBase64Secret(lookup, envProviderMasterKey)
	if err != nil {
		return Config{}, err
	}
	if len(providerMasterKey) != 0 && len(providerMasterKey) != secrets.AES256KeySize {
		return Config{}, fmt.Errorf("parse %s: decoded value must contain exactly %d bytes", envProviderMasterKey, secrets.AES256KeySize)
	}
	providerKeyVersion := envOrDefault(lookup, envProviderKeyVersion, defaultProviderKeyVersion)
	if err := secrets.ValidateKeyVersion(strings.TrimSpace(providerKeyVersion)); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", envProviderKeyVersion, err)
	}
	providerHTTPTimeout, err := durationEnvOrDefault(lookup, envProviderHTTPTimeout, defaultProviderHTTPTimeout)
	if err != nil {
		return Config{}, err
	}
	providerMaxRequestBytes, err := int64EnvOrDefault(lookup, envProviderMaxRequestBytes, defaultProviderMaxRequest)
	if err != nil {
		return Config{}, err
	}
	providerMaxResponseBytes, err := int64EnvOrDefault(lookup, envProviderMaxResponseBytes, defaultProviderMaxResponse)
	if err != nil {
		return Config{}, err
	}
	webhookBatchSize, err := int32EnvOrDefault(lookup, envWebhookBatch, defaultWebhookBatch)
	if err != nil {
		return Config{}, err
	}
	webhookConcurrencyDefault := defaultWebhookConcurrency
	if webhookBatchSize < webhookConcurrencyDefault {
		webhookConcurrencyDefault = webhookBatchSize
	}
	webhookConcurrency, err := int32EnvOrDefault(lookup, envWebhookConcurrency, webhookConcurrencyDefault)
	if err != nil {
		return Config{}, err
	}
	webhookLease, err := durationEnvOrDefault(lookup, envWebhookLease, defaultWebhookLease)
	if err != nil {
		return Config{}, err
	}
	webhookOperationTimeout, err := durationEnvOrDefault(lookup, envWebhookOperation, defaultWebhookOperation)
	if err != nil {
		return Config{}, err
	}
	webhookHTTPTimeout, err := durationEnvOrDefault(lookup, envWebhookHTTP, defaultWebhookHTTP)
	if err != nil {
		return Config{}, err
	}
	webhookPollInterval, err := durationEnvOrDefault(lookup, envWebhookPoll, defaultWebhookPoll)
	if err != nil {
		return Config{}, err
	}
	webhookMinimumRetryBackoff, err := durationEnvOrDefault(lookup, envWebhookMinBackoff, defaultWebhookMinBackoff)
	if err != nil {
		return Config{}, err
	}
	webhookMaximumRetryBackoff, err := durationEnvOrDefault(lookup, envWebhookMaxBackoff, defaultWebhookMaxBackoff)
	if err != nil {
		return Config{}, err
	}
	webhookMaxAttempts, err := int32EnvOrDefault(lookup, envWebhookAttempts, defaultWebhookAttempts)
	if err != nil {
		return Config{}, err
	}
	webhookMaxResponseBytes, err := int64EnvOrDefault(lookup, envWebhookMaxResponse, defaultWebhookMaxResponse)
	if err != nil {
		return Config{}, err
	}
	webhookRequireHTTPS, err := boolEnvOrDefault(lookup, envWebhookRequireHTTPS, defaultWebhookRequireHTTPS)
	if err != nil {
		return Config{}, err
	}
	redisPoolSize, err := int32EnvOrDefault(lookup, envRedisPoolSize, defaultRedisPoolSize)
	if err != nil {
		return Config{}, err
	}
	redisMinIdle, err := int32EnvOrDefault(lookup, envRedisMinIdle, defaultRedisMinIdle)
	if err != nil {
		return Config{}, err
	}
	redisConnectTimeout, err := durationEnvOrDefault(lookup, envRedisConnect, defaultRedisConnect)
	if err != nil {
		return Config{}, err
	}
	redisOperationTimeout, err := durationEnvOrDefault(lookup, envRedisOperation, defaultRedisOperation)
	if err != nil {
		return Config{}, err
	}
	outboxBatchSize, err := int32EnvOrDefault(lookup, envOutboxBatch, defaultOutboxBatch)
	if err != nil {
		return Config{}, err
	}
	rebuildBatchSize, err := int32EnvOrDefault(lookup, envRebuildBatch, defaultRebuildBatch)
	if err != nil {
		return Config{}, err
	}
	schedulerPollInterval, err := durationEnvOrDefault(lookup, envSchedulerPoll, defaultSchedulerPoll)
	if err != nil {
		return Config{}, err
	}
	outboxLease, err := durationEnvOrDefault(lookup, envOutboxLease, defaultOutboxLease)
	if err != nil {
		return Config{}, err
	}
	maxDeliveryAttempts, err := int32EnvOrDefault(lookup, envOutboxAttempts, defaultOutboxAttempts)
	if err != nil {
		return Config{}, err
	}
	minimumRetryBackoff, err := durationEnvOrDefault(lookup, envOutboxMinBackoff, defaultOutboxMinBackoff)
	if err != nil {
		return Config{}, err
	}
	maximumRetryBackoff, err := durationEnvOrDefault(lookup, envOutboxMaxBackoff, defaultOutboxMaxBackoff)
	if err != nil {
		return Config{}, err
	}
	reconcilerBatchSize, err := int32EnvOrDefault(lookup, envReconcilerBatch, defaultReconcilerBatch)
	if err != nil {
		return Config{}, err
	}
	reconcilerConcurrency, err := int32EnvOrDefault(lookup, envReconcilerConcurrency, defaultReconcilerConcurrency)
	if err != nil {
		return Config{}, err
	}
	reconcilerLease, err := durationEnvOrDefault(lookup, envReconcilerLease, defaultReconcilerLease)
	if err != nil {
		return Config{}, err
	}
	reconcilerOperationTimeout, err := durationEnvOrDefault(lookup, envReconcilerOperation, defaultReconcilerOperation)
	if err != nil {
		return Config{}, err
	}
	reconcilerPollInterval, err := durationEnvOrDefault(lookup, envReconcilerPoll, defaultReconcilerPoll)
	if err != nil {
		return Config{}, err
	}
	reconcilerMinimumRetryBackoff, err := durationEnvOrDefault(lookup, envReconcilerMinBackoff, defaultReconcilerMinBackoff)
	if err != nil {
		return Config{}, err
	}
	reconcilerMaximumRetryBackoff, err := durationEnvOrDefault(lookup, envReconcilerMaxBackoff, defaultReconcilerMaxBackoff)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairBatchSize, err := int32EnvOrDefault(lookup, envFinalizationRepairBatch, defaultFinalizationRepairBatch)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairConcurrency, err := int32EnvOrDefault(lookup, envFinalizationRepairConcurrency, defaultFinalizationRepairConcurrency)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairLease, err := durationEnvOrDefault(lookup, envFinalizationRepairLease, defaultFinalizationRepairLease)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairOperationTimeout, err := durationEnvOrDefault(lookup, envFinalizationRepairOperation, defaultFinalizationRepairOperation)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairPollInterval, err := durationEnvOrDefault(lookup, envFinalizationRepairPoll, defaultFinalizationRepairPoll)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairMinimumRetryBackoff, err := durationEnvOrDefault(lookup, envFinalizationRepairMinBackoff, defaultFinalizationRepairMinBackoff)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairMaximumRetryBackoff, err := durationEnvOrDefault(lookup, envFinalizationRepairMaxBackoff, defaultFinalizationRepairMaxBackoff)
	if err != nil {
		return Config{}, err
	}
	finalizationRepairDiscoveryGrace, err := durationEnvOrDefault(lookup, envFinalizationRepairDiscoveryGrace, defaultFinalizationRepairDiscoveryGrace)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupBatchSize, err := int32EnvOrDefault(lookup, envArtifactCleanupBatch, defaultArtifactCleanupBatch)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupConcurrency, err := int32EnvOrDefault(lookup, envArtifactCleanupConcurrency, defaultArtifactCleanupConcurrency)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupLease, err := durationEnvOrDefault(lookup, envArtifactCleanupLease, defaultArtifactCleanupLease)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupOperationTimeout, err := durationEnvOrDefault(lookup, envArtifactCleanupOperation, defaultArtifactCleanupOperation)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupPollInterval, err := durationEnvOrDefault(lookup, envArtifactCleanupPoll, defaultArtifactCleanupPoll)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupMinimumRetryBackoff, err := durationEnvOrDefault(lookup, envArtifactCleanupMinBackoff, defaultArtifactCleanupMinBackoff)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupMaximumRetryBackoff, err := durationEnvOrDefault(lookup, envArtifactCleanupMaxBackoff, defaultArtifactCleanupMaxBackoff)
	if err != nil {
		return Config{}, err
	}
	artifactCleanupDiscoveryGrace, err := durationEnvOrDefault(lookup, envArtifactCleanupDiscoveryGrace, defaultArtifactCleanupDiscoveryGrace)
	if err != nil {
		return Config{}, err
	}
	workerReservePoll, err := durationEnvOrDefault(lookup, envWorkerReservePoll, defaultWorkerReservePoll)
	if err != nil {
		return Config{}, err
	}
	workerActionLease, err := durationEnvOrDefault(lookup, envWorkerActionLease, defaultWorkerActionLease)
	if err != nil {
		return Config{}, err
	}
	workerLeaseRenew, err := durationEnvOrDefault(lookup, envWorkerLeaseRenew, defaultWorkerLeaseRenew)
	if err != nil {
		return Config{}, err
	}
	workerActionTimeout, err := durationEnvOrDefault(lookup, envWorkerActionTimeout, defaultWorkerActionTimeout)
	if err != nil {
		return Config{}, err
	}
	inputPreparationTimeout, err := durationEnvOrDefault(lookup, envInputPreparationTimeout, defaultInputPreparationTimeout)
	if err != nil {
		return Config{}, err
	}
	workerRetryDelay, err := durationEnvOrDefault(lookup, envWorkerRetryDelay, defaultWorkerRetryDelay)
	if err != nil {
		return Config{}, err
	}
	artifactMaxBytes, err := int64EnvOrDefault(lookup, envArtifactMaxBytes, defaultArtifactMaxBytes)
	if err != nil {
		return Config{}, err
	}
	base64ArtifactMaxBytes, err := int64EnvOrDefault(lookup, envBase64ArtifactMaxBytes, defaultBase64ArtifactBytes)
	if err != nil {
		return Config{}, err
	}
	base64TotalMaxBytes, err := int64EnvOrDefault(lookup, envBase64TotalMaxBytes, defaultBase64TotalBytes)
	if err != nil {
		return Config{}, err
	}
	base64InFlightMaxBytes, err := int64EnvOrDefault(lookup, envBase64InFlightMaxBytes, defaultBase64InFlightBytes)
	if err != nil {
		return Config{}, err
	}
	artifactURLTTL, err := durationEnvOrDefault(lookup, envArtifactURLTTL, defaultArtifactURLTTL)
	if err != nil {
		return Config{}, err
	}
	objectStoreDriver := strings.ToLower(strings.TrimSpace(envOrDefault(lookup, envObjectStoreDriver, defaultObjectStoreDriver)))
	switch objectStoreDriver {
	case "local", "s3":
	default:
		return Config{}, fmt.Errorf("parse %s: unsupported Object Store driver %q", envObjectStoreDriver, objectStoreDriver)
	}
	objectStoreEndpoint := strings.TrimSpace(envOrDefault(lookup, envObjectStoreEndpoint, ""))
	objectStorePublicEndpoint := strings.TrimSpace(envOrDefault(lookup, envObjectStorePublicEndpoint, ""))
	objectStoreBucket := strings.TrimSpace(envOrDefault(lookup, envObjectStoreBucket, ""))
	objectStoreAccessKey := envOrDefault(lookup, envObjectStoreAccessKey, "")
	objectStoreSecretKey := envOrDefault(lookup, envObjectStoreSecretKey, "")
	objectStoreSessionToken := envOrDefault(lookup, envObjectStoreSessionToken, "")
	objectStoreRegion := strings.TrimSpace(envOrDefault(lookup, envObjectStoreRegion, ""))
	objectStoreSecure, err := boolEnvOrDefault(lookup, envObjectStoreSecure, false)
	if err != nil {
		return Config{}, err
	}
	objectStorePathStyle, err := boolEnvOrDefault(lookup, envObjectStorePathStyle, defaultObjectStorePathStyle)
	if err != nil {
		return Config{}, err
	}

	set := flag.NewFlagSet("media2api", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	roleValue := set.String("role", roleDefault, "runtime role")
	addressValue := set.String("http-addr", addressDefault, "HTTP listen address")
	shutdownValue := set.Duration("shutdown-timeout", shutdownDefault, "graceful shutdown timeout")
	logLevelValue := set.String("log-level", logLevelDefault, "log level")
	if err := set.Parse(args); err != nil {
		return Config{}, err
	}
	if set.NArg() != 0 {
		return Config{}, fmt.Errorf("unexpected arguments: %s", strings.Join(set.Args(), " "))
	}

	role, err := ParseRole(*roleValue)
	if err != nil {
		return Config{}, err
	}
	if strings.TrimSpace(*addressValue) == "" {
		return Config{}, errors.New("HTTP address must not be empty")
	}
	if *shutdownValue <= 0 {
		return Config{}, errors.New("shutdown timeout must be positive")
	}
	if operatorMaxInFlight < 1 || operatorMaxInFlight > 10000 {
		return Config{}, errors.New("Operator maximum in-flight requests must be between 1 and 10000")
	}
	if role.IncludesOperator() {
		if err := operatorhttp.ValidateToken(operatorToken); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", envOperatorToken, err)
		}
	}
	if ingressSessionTTL < time.Second || inputArtifactRetention < ingressSessionTTL {
		return Config{}, errors.New("Artifact Ingress Session TTL and Input Artifact retention are invalid")
	}
	if nativeSyncWaitTimeout <= 0 || nativeSyncPollMin <= 0 || nativeSyncPollMax < nativeSyncPollMin || nativeSyncPollMin >= nativeSyncWaitTimeout {
		return Config{}, errors.New("native sync wait timeout and poll intervals are invalid")
	}
	if clientTemplateRefreshInterval < time.Second || clientTemplateRefreshTimeout < 100*time.Millisecond || clientTemplateRefreshTimeout > clientTemplateRefreshInterval {
		return Config{}, errors.New("Client Template refresh interval and timeout are invalid")
	}
	if providerTemplateRefreshInterval < time.Second || providerTemplateRefreshTimeout < 100*time.Millisecond || providerTemplateRefreshTimeout > providerTemplateRefreshInterval {
		return Config{}, errors.New("Provider Template refresh interval and timeout are invalid")
	}
	if databaseMaxConnections < 1 {
		return Config{}, errors.New("database maximum connections must be positive")
	}
	if databaseMinConnections < 0 || databaseMinConnections > databaseMaxConnections {
		return Config{}, errors.New("database minimum connections must be between zero and the maximum")
	}
	if databaseConnectTimeout <= 0 {
		return Config{}, errors.New("database connect timeout must be positive")
	}
	if redisPoolSize < 1 || redisPoolSize > 1000 {
		return Config{}, errors.New("Redis pool size must be between 1 and 1000")
	}
	if redisMinIdle < 0 || redisMinIdle > redisPoolSize {
		return Config{}, errors.New("Redis minimum idle connections must be between zero and the pool size")
	}
	if redisConnectTimeout <= 0 || redisOperationTimeout <= 0 {
		return Config{}, errors.New("Redis timeouts must be positive")
	}
	if outboxBatchSize < 1 || outboxBatchSize > 1000 || rebuildBatchSize < 1 || rebuildBatchSize > 1000 {
		return Config{}, errors.New("Scheduler batch sizes must be between 1 and 1000")
	}
	if schedulerPollInterval <= 0 || outboxLease < time.Millisecond {
		return Config{}, errors.New("Scheduler poll interval and Outbox lease must be positive")
	}
	if maxDeliveryAttempts < 1 {
		return Config{}, errors.New("Scheduler maximum delivery attempts must be positive")
	}
	if minimumRetryBackoff < time.Millisecond || maximumRetryBackoff < minimumRetryBackoff {
		return Config{}, errors.New("Scheduler retry backoff bounds are invalid")
	}
	if reconcilerBatchSize < 1 || reconcilerBatchSize > 1000 {
		return Config{}, errors.New("Reconciler batch size must be between 1 and 1000")
	}
	if reconcilerConcurrency < 1 || reconcilerConcurrency > reconcilerBatchSize {
		return Config{}, errors.New("Reconciler concurrency must be between 1 and the batch size")
	}
	if reconcilerLease < time.Millisecond || reconcilerOperationTimeout < time.Millisecond ||
		reconcilerPollInterval < time.Millisecond || reconcilerOperationTimeout >= reconcilerLease {
		return Config{}, errors.New("Reconciler timing configuration is invalid")
	}
	reconcilerWaves := (reconcilerBatchSize + reconcilerConcurrency - 1) / reconcilerConcurrency
	if reconcilerOperationTimeout >= reconcilerLease/time.Duration(1+2*reconcilerWaves) {
		return Config{}, errors.New("Reconciler lease must cover the claim and two bounded operations for every concurrent batch wave")
	}
	if reconcilerMinimumRetryBackoff < time.Millisecond || reconcilerMaximumRetryBackoff < reconcilerMinimumRetryBackoff {
		return Config{}, errors.New("Reconciler retry backoff bounds are invalid")
	}
	if finalizationRepairBatchSize < 1 || finalizationRepairBatchSize > 1000 {
		return Config{}, errors.New("Finalization Repair batch size must be between 1 and 1000")
	}
	if finalizationRepairConcurrency < 1 || finalizationRepairConcurrency > finalizationRepairBatchSize {
		return Config{}, errors.New("Finalization Repair concurrency must be between 1 and the batch size")
	}
	if finalizationRepairLease < time.Millisecond || finalizationRepairOperationTimeout < time.Millisecond ||
		finalizationRepairPollInterval < time.Millisecond || finalizationRepairOperationTimeout >= finalizationRepairLease {
		return Config{}, errors.New("Finalization Repair timing configuration is invalid")
	}
	finalizationRepairWaves := (finalizationRepairBatchSize + finalizationRepairConcurrency - 1) / finalizationRepairConcurrency
	if finalizationRepairOperationTimeout >= finalizationRepairLease/time.Duration(1+2*finalizationRepairWaves) {
		return Config{}, errors.New("Finalization Repair lease must cover the claim and two bounded operations for every batch wave")
	}
	if finalizationRepairMinimumRetryBackoff < time.Millisecond || finalizationRepairMaximumRetryBackoff < finalizationRepairMinimumRetryBackoff {
		return Config{}, errors.New("Finalization Repair retry backoff bounds are invalid")
	}
	if finalizationRepairDiscoveryGrace < 0 {
		return Config{}, errors.New("Finalization Repair discovery grace cannot be negative")
	}
	if artifactCleanupBatchSize < 1 || artifactCleanupBatchSize > 1000 {
		return Config{}, errors.New("Artifact Cleanup batch size must be between 1 and 1000")
	}
	if artifactCleanupConcurrency < 1 || artifactCleanupConcurrency > artifactCleanupBatchSize {
		return Config{}, errors.New("Artifact Cleanup concurrency must be between 1 and the batch size")
	}
	if artifactCleanupLease < time.Millisecond || artifactCleanupOperationTimeout < time.Millisecond ||
		artifactCleanupPollInterval < time.Millisecond || artifactCleanupOperationTimeout >= artifactCleanupLease {
		return Config{}, errors.New("Artifact Cleanup timing configuration is invalid")
	}
	artifactCleanupWaves := (artifactCleanupBatchSize + artifactCleanupConcurrency - 1) / artifactCleanupConcurrency
	if artifactCleanupOperationTimeout >= artifactCleanupLease/time.Duration(1+3*artifactCleanupWaves) {
		return Config{}, errors.New("Artifact Cleanup lease must cover the claim and three bounded operations for every concurrent batch wave")
	}
	if artifactCleanupMinimumRetryBackoff < time.Millisecond || artifactCleanupMaximumRetryBackoff < artifactCleanupMinimumRetryBackoff {
		return Config{}, errors.New("Artifact Cleanup retry backoff bounds are invalid")
	}
	if artifactCleanupDiscoveryGrace < 0 {
		return Config{}, errors.New("Artifact Cleanup discovery grace cannot be negative")
	}
	if webhookBatchSize < 1 || webhookBatchSize > 1000 {
		return Config{}, errors.New("Webhook batch size must be between 1 and 1000")
	}
	if webhookConcurrency < 1 || webhookConcurrency > webhookBatchSize {
		return Config{}, errors.New("Webhook concurrency must be between 1 and the batch size")
	}
	if webhookLease < time.Millisecond || webhookOperationTimeout < time.Millisecond || webhookOperationTimeout >= webhookLease || webhookHTTPTimeout < time.Millisecond || webhookHTTPTimeout > webhookOperationTimeout {
		return Config{}, errors.New("Webhook lease and timeout configuration is invalid")
	}
	webhookWaves := (webhookBatchSize + webhookConcurrency - 1) / webhookConcurrency
	if webhookOperationTimeout >= webhookLease/time.Duration(1+3*webhookWaves) {
		return Config{}, errors.New("Webhook lease must cover claim, network, and state operations for every concurrent batch wave")
	}
	if webhookPollInterval < time.Millisecond {
		return Config{}, errors.New("Webhook poll interval must be at least one millisecond")
	}
	if webhookMinimumRetryBackoff < time.Millisecond || webhookMaximumRetryBackoff < webhookMinimumRetryBackoff {
		return Config{}, errors.New("Webhook retry backoff bounds are invalid")
	}
	if webhookMaxAttempts < 1 || webhookMaxAttempts > 100000 {
		return Config{}, errors.New("Webhook maximum attempts must be between 1 and 100000")
	}
	if webhookMaxResponseBytes < 1 || webhookMaxResponseBytes > 64<<20 {
		return Config{}, errors.New("Webhook maximum response bytes must be between 1 and 67108864")
	}
	if workerReservePoll < time.Millisecond || workerActionLease < time.Millisecond || workerLeaseRenew < time.Millisecond ||
		workerLeaseRenew >= workerActionLease || workerActionTimeout < time.Millisecond || inputPreparationTimeout < time.Millisecond || workerRetryDelay < time.Millisecond {
		return Config{}, errors.New("Worker timing configuration is invalid")
	}
	if artifactMaxBytes < 1 {
		return Config{}, errors.New("Artifact maximum object bytes must be positive")
	}
	if operatorUsageImageStagingBytes < 1 {
		return Config{}, errors.New("Operator usage image staging maximum bytes must be positive")
	}
	if role.IncludesOperator() && operatorUsageImageStagingBytes < artifactMaxBytes {
		return Config{}, errors.New("Operator usage image staging maximum bytes must be at least Artifact maximum object bytes")
	}
	if base64ArtifactMaxBytes < 1 || base64TotalMaxBytes < base64ArtifactMaxBytes || base64InFlightMaxBytes < base64TotalMaxBytes {
		return Config{}, errors.New("Base64 Artifact limits must be positive and ordered per-Artifact, per-request, then process in-flight")
	}
	if artifactURLTTL < time.Second || artifactURLTTL > 7*24*time.Hour {
		return Config{}, errors.New("Artifact signed URL TTL must be between one second and seven days")
	}
	if providerHTTPTimeout <= 0 || providerMaxRequestBytes < 1 || providerMaxResponseBytes < 1 {
		return Config{}, errors.New("Provider HTTP timeout and byte limits must be positive")
	}
	objectStoreRoot := strings.TrimSpace(envOrDefault(lookup, envObjectStoreRoot, defaultObjectStoreRoot))
	if objectStoreDriver == "local" && objectStoreRoot == "" {
		return Config{}, errors.New("Object Store root must not be empty")
	}
	if objectStoreDriver != "local" {
		if objectStoreEndpoint == "" || objectStoreBucket == "" || strings.TrimSpace(objectStoreAccessKey) == "" || strings.TrimSpace(objectStoreSecretKey) == "" {
			return Config{}, fmt.Errorf("%s, %s, %s, and %s are required for Object Store driver %q", envObjectStoreEndpoint, envObjectStoreBucket, envObjectStoreAccessKey, envObjectStoreSecretKey, objectStoreDriver)
		}
		if objectStorePublicEndpoint != "" {
			if err := objectstores3.ValidateEndpoint(objectStorePublicEndpoint, objectStoreSecure); err != nil {
				return Config{}, fmt.Errorf("parse %s: %w", envObjectStorePublicEndpoint, err)
			}
		}
	}
	schedulerDomain := strings.TrimSpace(envOrDefault(lookup, envSchedulerDomain, defaultSchedulerDomain))
	if _, err := scheduling.ParseDomain(schedulerDomain); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", envSchedulerDomain, err)
	}

	level, err := parseLogLevel(*logLevelValue)
	if err != nil {
		return Config{}, err
	}

	return Config{
		Role:                                  role,
		HTTPAddress:                           *addressValue,
		ShutdownTimeout:                       *shutdownValue,
		LogLevel:                              level,
		OperatorToken:                         operatorToken,
		OperatorMaxInFlight:                   int(operatorMaxInFlight),
		OperatorUsageImageStagingMaxBytes:     operatorUsageImageStagingBytes,
		IngressSessionTTL:                     ingressSessionTTL,
		InputArtifactRetention:                inputArtifactRetention,
		NativeSyncWaitTimeout:                 nativeSyncWaitTimeout,
		NativeSyncPollMinInterval:             nativeSyncPollMin,
		NativeSyncPollMaxInterval:             nativeSyncPollMax,
		ClientTemplateRefreshInterval:         clientTemplateRefreshInterval,
		ClientTemplateRefreshTimeout:          clientTemplateRefreshTimeout,
		ProviderTemplateRefreshInterval:       providerTemplateRefreshInterval,
		ProviderTemplateRefreshTimeout:        providerTemplateRefreshTimeout,
		DatabaseURL:                           strings.TrimSpace(envOrDefault(lookup, envDatabaseURL, "")),
		DatabaseMaxConnections:                databaseMaxConnections,
		DatabaseMinConnections:                databaseMinConnections,
		DatabaseConnectTimeout:                databaseConnectTimeout,
		ClientKeyPepper:                       clientKeyPepper,
		RedisURL:                              strings.TrimSpace(envOrDefault(lookup, envRedisURL, "")),
		RedisPoolSize:                         int(redisPoolSize),
		RedisMinIdleConnections:               int(redisMinIdle),
		RedisConnectTimeout:                   redisConnectTimeout,
		RedisOperationTimeout:                 redisOperationTimeout,
		SchedulerDomain:                       schedulerDomain,
		SchedulerOutboxBatchSize:              int(outboxBatchSize),
		SchedulerRebuildBatchSize:             int(rebuildBatchSize),
		SchedulerPollInterval:                 schedulerPollInterval,
		SchedulerOutboxLease:                  outboxLease,
		SchedulerMaxDeliveryAttempts:          int(maxDeliveryAttempts),
		SchedulerMinimumRetryBackoff:          minimumRetryBackoff,
		SchedulerMaximumRetryBackoff:          maximumRetryBackoff,
		ReconcilerBatchSize:                   int(reconcilerBatchSize),
		ReconcilerConcurrency:                 int(reconcilerConcurrency),
		ReconcilerLease:                       reconcilerLease,
		ReconcilerOperationTimeout:            reconcilerOperationTimeout,
		ReconcilerPollInterval:                reconcilerPollInterval,
		ReconcilerMinimumRetryBackoff:         reconcilerMinimumRetryBackoff,
		ReconcilerMaximumRetryBackoff:         reconcilerMaximumRetryBackoff,
		FinalizationRepairBatchSize:           int(finalizationRepairBatchSize),
		FinalizationRepairConcurrency:         int(finalizationRepairConcurrency),
		FinalizationRepairLease:               finalizationRepairLease,
		FinalizationRepairOperationTimeout:    finalizationRepairOperationTimeout,
		FinalizationRepairPollInterval:        finalizationRepairPollInterval,
		FinalizationRepairMinimumRetryBackoff: finalizationRepairMinimumRetryBackoff,
		FinalizationRepairMaximumRetryBackoff: finalizationRepairMaximumRetryBackoff,
		FinalizationRepairDiscoveryGrace:      finalizationRepairDiscoveryGrace,
		ArtifactCleanupBatchSize:              int(artifactCleanupBatchSize),
		ArtifactCleanupConcurrency:            int(artifactCleanupConcurrency),
		ArtifactCleanupLease:                  artifactCleanupLease,
		ArtifactCleanupOperationTimeout:       artifactCleanupOperationTimeout,
		ArtifactCleanupPollInterval:           artifactCleanupPollInterval,
		ArtifactCleanupMinimumRetryBackoff:    artifactCleanupMinimumRetryBackoff,
		ArtifactCleanupMaximumRetryBackoff:    artifactCleanupMaximumRetryBackoff,
		ArtifactCleanupDiscoveryGrace:         artifactCleanupDiscoveryGrace,
		WorkerReservePollInterval:             workerReservePoll,
		WorkerActionLease:                     workerActionLease,
		WorkerLeaseRenewInterval:              workerLeaseRenew,
		WorkerActionTimeout:                   workerActionTimeout,
		InputPreparationTimeout:               inputPreparationTimeout,
		WorkerRetryDelay:                      workerRetryDelay,
		ArtifactMaxObjectBytes:                artifactMaxBytes,
		Base64ArtifactMaxBytes:                base64ArtifactMaxBytes,
		Base64TotalMaxBytes:                   base64TotalMaxBytes,
		Base64InFlightMaxBytes:                base64InFlightMaxBytes,
		ArtifactURLTTL:                        artifactURLTTL,
		ObjectStoreDriver:                     objectStoreDriver,
		ObjectStoreRoot:                       objectStoreRoot,
		ObjectStoreEndpoint:                   objectStoreEndpoint,
		ObjectStorePublicEndpoint:             objectStorePublicEndpoint,
		ObjectStoreBucket:                     objectStoreBucket,
		ObjectStoreAccessKey:                  objectStoreAccessKey,
		ObjectStoreSecretKey:                  objectStoreSecretKey,
		ObjectStoreSessionToken:               objectStoreSessionToken,
		ObjectStoreRegion:                     objectStoreRegion,
		ObjectStoreSecure:                     objectStoreSecure,
		ObjectStorePathStyle:                  objectStorePathStyle,
		ProviderMasterKey:                     append([]byte(nil), providerMasterKey...),
		ProviderKeyVersion:                    strings.TrimSpace(providerKeyVersion),
		ProviderHTTPTimeout:                   providerHTTPTimeout,
		ProviderMaxRequestBytes:               providerMaxRequestBytes,
		ProviderMaxResponseBytes:              providerMaxResponseBytes,
		WebhookBatchSize:                      int(webhookBatchSize),
		WebhookConcurrency:                    int(webhookConcurrency),
		WebhookLease:                          webhookLease,
		WebhookOperationTimeout:               webhookOperationTimeout,
		WebhookHTTPTimeout:                    webhookHTTPTimeout,
		WebhookPollInterval:                   webhookPollInterval,
		WebhookMinimumRetryBackoff:            webhookMinimumRetryBackoff,
		WebhookMaximumRetryBackoff:            webhookMaximumRetryBackoff,
		WebhookMaxAttempts:                    int(webhookMaxAttempts),
		WebhookMaxResponseBytes:               webhookMaxResponseBytes,
		WebhookRequireHTTPS:                   webhookRequireHTTPS,
	}, nil
}

func envOrDefault(lookup envLookup, key, fallback string) string {
	if value, ok := lookup(key); ok && strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}

func durationEnvOrDefault(lookup envLookup, key string, fallback time.Duration) (time.Duration, error) {
	value, ok := lookup(key)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return duration, nil
}

func parseLogLevel(value string) (slog.Level, error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.ToLower(strings.TrimSpace(value)))); err != nil {
		return 0, fmt.Errorf("parse log level: %w", err)
	}
	return level, nil
}

func int32EnvOrDefault(lookup envLookup, key string, fallback int32) (int32, error) {
	value, ok := lookup(key)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return int32(parsed), nil
}

func int64EnvOrDefault(lookup envLookup, key string, fallback int64) (int64, error) {
	value, ok := lookup(key)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", key, err)
	}
	return parsed, nil
}

func boolEnvOrDefault(lookup envLookup, key string, fallback bool) (bool, error) {
	value, ok := lookup(key)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return false, fmt.Errorf("parse %s: %w", key, err)
	}
	return parsed, nil
}

func optionalBase64Secret(lookup envLookup, key string) ([]byte, error) {
	value, ok := lookup(key)
	if !ok || strings.TrimSpace(value) == "" {
		return nil, nil
	}
	encoded := strings.TrimSpace(value)
	encodings := []*base64.Encoding{
		base64.RawURLEncoding,
		base64.URLEncoding,
		base64.RawStdEncoding,
		base64.StdEncoding,
	}
	for _, encoding := range encodings {
		decoded, err := encoding.DecodeString(encoded)
		if err == nil {
			if len(decoded) < 32 {
				return nil, fmt.Errorf("parse %s: decoded value must contain at least 32 bytes", key)
			}
			return decoded, nil
		}
	}
	return nil, fmt.Errorf("parse %s: value must be Base64 encoded", key)
}
