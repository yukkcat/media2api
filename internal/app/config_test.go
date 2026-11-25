package app

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"testing"
	"time"
)

func TestLoadConfigDefaults(t *testing.T) {
	t.Parallel()

	defaultOperatorToken := "0123456789abcdef0123456789abcdef"
	cfg, err := LoadConfig(nil, func(key string) (string, bool) {
		if key == envOperatorToken {
			return defaultOperatorToken, true
		}
		return "", false
	})
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.Role != RoleAll {
		t.Fatalf("Role = %q, want %q", cfg.Role, RoleAll)
	}
	if cfg.HTTPAddress != defaultHTTPAddress {
		t.Fatalf("HTTPAddress = %q, want %q", cfg.HTTPAddress, defaultHTTPAddress)
	}
	if cfg.ShutdownTimeout != defaultShutdown {
		t.Fatalf("ShutdownTimeout = %s, want %s", cfg.ShutdownTimeout, defaultShutdown)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("LogLevel = %s, want info", cfg.LogLevel)
	}
	if cfg.OperatorToken != defaultOperatorToken || cfg.OperatorMaxInFlight != int(defaultOperatorMaxInFlight) {
		t.Fatalf("Operator defaults = token bytes %d max in flight %d", len(cfg.OperatorToken), cfg.OperatorMaxInFlight)
	}
	if cfg.OperatorUsageImageStagingMaxBytes != defaultOperatorUsageImageStagingBytes {
		t.Fatalf("Operator usage image staging default = %d", cfg.OperatorUsageImageStagingMaxBytes)
	}
	if cfg.IngressSessionTTL != defaultIngressSessionTTL || cfg.InputArtifactRetention != defaultInputRetention {
		t.Fatalf("Artifact Ingress defaults = %+v", cfg)
	}
	if cfg.NativeSyncWaitTimeout != defaultNativeSyncWaitTimeout || cfg.NativeSyncPollMinInterval != defaultNativeSyncPollMin || cfg.NativeSyncPollMaxInterval != defaultNativeSyncPollMax {
		t.Fatalf("Native Sync defaults = timeout %s poll %s..%s", cfg.NativeSyncWaitTimeout, cfg.NativeSyncPollMinInterval, cfg.NativeSyncPollMaxInterval)
	}
	if cfg.ClientTemplateRefreshInterval != defaultClientTemplateRefreshInterval || cfg.ClientTemplateRefreshTimeout != defaultClientTemplateRefreshTimeout {
		t.Fatalf("Client Template refresh defaults = interval %s timeout %s", cfg.ClientTemplateRefreshInterval, cfg.ClientTemplateRefreshTimeout)
	}
	if cfg.ProviderTemplateRefreshInterval != defaultProviderTemplateRefreshInterval || cfg.ProviderTemplateRefreshTimeout != defaultProviderTemplateRefreshTimeout {
		t.Fatalf("Provider Template refresh defaults = interval %s timeout %s", cfg.ProviderTemplateRefreshInterval, cfg.ProviderTemplateRefreshTimeout)
	}
	if cfg.DatabaseMaxConnections != defaultDBMaxConns || cfg.DatabaseMinConnections != defaultDBMinConns || cfg.DatabaseConnectTimeout != defaultDBConnect {
		t.Fatalf("database defaults = max %d min %d timeout %s", cfg.DatabaseMaxConnections, cfg.DatabaseMinConnections, cfg.DatabaseConnectTimeout)
	}
	if cfg.DatabaseURL != "" || cfg.ClientKeyPepper != nil {
		t.Fatalf("optional database config = URL %q pepper bytes %d", cfg.DatabaseURL, len(cfg.ClientKeyPepper))
	}
	if cfg.RedisURL != "" || cfg.RedisPoolSize != int(defaultRedisPoolSize) || cfg.RedisMinIdleConnections != int(defaultRedisMinIdle) || cfg.RedisConnectTimeout != defaultRedisConnect || cfg.RedisOperationTimeout != defaultRedisOperation {
		t.Fatalf("Redis defaults = URL %q pool %d min idle %d connect %s operation %s", cfg.RedisURL, cfg.RedisPoolSize, cfg.RedisMinIdleConnections, cfg.RedisConnectTimeout, cfg.RedisOperationTimeout)
	}
	if cfg.SchedulerDomain != defaultSchedulerDomain || cfg.SchedulerOutboxBatchSize != int(defaultOutboxBatch) || cfg.SchedulerRebuildBatchSize != int(defaultRebuildBatch) || cfg.SchedulerPollInterval != defaultSchedulerPoll || cfg.SchedulerOutboxLease != defaultOutboxLease || cfg.SchedulerMaxDeliveryAttempts != int(defaultOutboxAttempts) || cfg.SchedulerMinimumRetryBackoff != defaultOutboxMinBackoff || cfg.SchedulerMaximumRetryBackoff != defaultOutboxMaxBackoff {
		t.Fatalf("Scheduler defaults = %+v", cfg)
	}
	if cfg.ReconcilerBatchSize != int(defaultReconcilerBatch) || cfg.ReconcilerConcurrency != int(defaultReconcilerConcurrency) || cfg.ReconcilerLease != defaultReconcilerLease || cfg.ReconcilerOperationTimeout != defaultReconcilerOperation || cfg.ReconcilerPollInterval != defaultReconcilerPoll || cfg.ReconcilerMinimumRetryBackoff != defaultReconcilerMinBackoff || cfg.ReconcilerMaximumRetryBackoff != defaultReconcilerMaxBackoff {
		t.Fatalf("Reconciler defaults = %+v", cfg)
	}
	if cfg.FinalizationRepairBatchSize != int(defaultFinalizationRepairBatch) || cfg.FinalizationRepairConcurrency != int(defaultFinalizationRepairConcurrency) || cfg.FinalizationRepairLease != defaultFinalizationRepairLease || cfg.FinalizationRepairOperationTimeout != defaultFinalizationRepairOperation || cfg.FinalizationRepairPollInterval != defaultFinalizationRepairPoll || cfg.FinalizationRepairMinimumRetryBackoff != defaultFinalizationRepairMinBackoff || cfg.FinalizationRepairMaximumRetryBackoff != defaultFinalizationRepairMaxBackoff || cfg.FinalizationRepairDiscoveryGrace != defaultFinalizationRepairDiscoveryGrace {
		t.Fatalf("Finalization Repair defaults = %+v", cfg)
	}
	if cfg.ArtifactCleanupBatchSize != int(defaultArtifactCleanupBatch) || cfg.ArtifactCleanupConcurrency != int(defaultArtifactCleanupConcurrency) || cfg.ArtifactCleanupLease != defaultArtifactCleanupLease || cfg.ArtifactCleanupOperationTimeout != defaultArtifactCleanupOperation || cfg.ArtifactCleanupPollInterval != defaultArtifactCleanupPoll || cfg.ArtifactCleanupMinimumRetryBackoff != defaultArtifactCleanupMinBackoff || cfg.ArtifactCleanupMaximumRetryBackoff != defaultArtifactCleanupMaxBackoff || cfg.ArtifactCleanupDiscoveryGrace != defaultArtifactCleanupDiscoveryGrace {
		t.Fatalf("Artifact Cleanup defaults = %+v", cfg)
	}
	if cfg.WorkerReservePollInterval != defaultWorkerReservePoll || cfg.WorkerActionLease != defaultWorkerActionLease || cfg.WorkerLeaseRenewInterval != defaultWorkerLeaseRenew || cfg.WorkerActionTimeout != defaultWorkerActionTimeout || cfg.InputPreparationTimeout != defaultInputPreparationTimeout || cfg.WorkerRetryDelay != defaultWorkerRetryDelay || cfg.ArtifactMaxObjectBytes != defaultArtifactMaxBytes || cfg.Base64ArtifactMaxBytes != defaultBase64ArtifactBytes || cfg.Base64TotalMaxBytes != defaultBase64TotalBytes || cfg.Base64InFlightMaxBytes != defaultBase64InFlightBytes || cfg.ArtifactURLTTL != defaultArtifactURLTTL || cfg.ObjectStoreDriver != defaultObjectStoreDriver || cfg.ObjectStoreRoot != defaultObjectStoreRoot || !cfg.ObjectStorePathStyle {
		t.Fatalf("Worker and Artifact defaults = %+v", cfg)
	}
	if cfg.ProviderMasterKey != nil || cfg.ProviderKeyVersion != defaultProviderKeyVersion || cfg.ProviderHTTPTimeout != defaultProviderHTTPTimeout || cfg.ProviderMaxRequestBytes != defaultProviderMaxRequest || cfg.ProviderMaxResponseBytes != defaultProviderMaxResponse {
		t.Fatalf("Provider defaults = %+v", cfg)
	}
	if cfg.WebhookBatchSize != int(defaultWebhookBatch) || cfg.WebhookConcurrency != int(defaultWebhookConcurrency) || cfg.WebhookLease != defaultWebhookLease || cfg.WebhookOperationTimeout != defaultWebhookOperation || cfg.WebhookHTTPTimeout != defaultWebhookHTTP || cfg.WebhookPollInterval != defaultWebhookPoll || cfg.WebhookMinimumRetryBackoff != defaultWebhookMinBackoff || cfg.WebhookMaximumRetryBackoff != defaultWebhookMaxBackoff || cfg.WebhookMaxAttempts != int(defaultWebhookAttempts) || cfg.WebhookMaxResponseBytes != defaultWebhookMaxResponse || !cfg.WebhookRequireHTTPS {
		t.Fatalf("Webhook defaults = %+v", cfg)
	}
}

func TestLoadConfigReadsDatabaseSettingsWithoutExposingSecretFlags(t *testing.T) {
	t.Parallel()

	pepper := []byte("0123456789abcdef0123456789abcdef")
	values := map[string]string{
		envOperatorToken:                    "0123456789abcdef0123456789abcdef",
		envDatabaseURL:                      "postgres://example/media2api",
		envDBMaxConns:                       "40",
		envDBMinConns:                       "4",
		envDBConnect:                        "3s",
		envClientKeyPepper:                  base64.RawURLEncoding.EncodeToString(pepper),
		envOperatorMaxInFlight:              "23",
		envOperatorUsageImageStagingBytes:   "1234567",
		envIngressSessionTTL:                "20m",
		envInputArtifactRetention:           "48h",
		envNativeSyncWaitTimeout:            "30s",
		envNativeSyncPollMin:                "100ms",
		envNativeSyncPollMax:                "1500ms",
		envClientTemplateRefreshInterval:    "45s",
		envClientTemplateRefreshTimeout:     "4s",
		envProviderTemplateRefreshInterval:  "50s",
		envProviderTemplateRefreshTimeout:   "3s",
		envRedisURL:                         "redis://cache.internal:6379/0",
		envRedisPoolSize:                    "40",
		envRedisMinIdle:                     "4",
		envRedisConnect:                     "4s",
		envRedisOperation:                   "1500ms",
		envSchedulerDomain:                  "m2a:{img:007}",
		envOutboxBatch:                      "64",
		envRebuildBatch:                     "96",
		envSchedulerPoll:                    "100ms",
		envOutboxLease:                      "45s",
		envOutboxAttempts:                   "12",
		envOutboxMinBackoff:                 "500ms",
		envOutboxMaxBackoff:                 "1m",
		envReconcilerBatch:                  "24",
		envReconcilerConcurrency:            "6",
		envReconcilerLease:                  "40s",
		envReconcilerOperation:              "3s",
		envReconcilerPoll:                   "750ms",
		envReconcilerMinBackoff:             "2s",
		envReconcilerMaxBackoff:             "2m",
		envFinalizationRepairBatch:          "24",
		envFinalizationRepairConcurrency:    "6",
		envFinalizationRepairLease:          "40s",
		envFinalizationRepairOperation:      "3s",
		envFinalizationRepairPoll:           "750ms",
		envFinalizationRepairMinBackoff:     "2s",
		envFinalizationRepairMaxBackoff:     "2m",
		envFinalizationRepairDiscoveryGrace: "12m",
		envArtifactCleanupBatch:             "40",
		envArtifactCleanupConcurrency:       "5",
		envArtifactCleanupLease:             "3m",
		envArtifactCleanupOperation:         "4s",
		envArtifactCleanupPoll:              "2s",
		envArtifactCleanupMinBackoff:        "3s",
		envArtifactCleanupMaxBackoff:        "4m",
		envArtifactCleanupDiscoveryGrace:    "12m",
		envWorkerReservePoll:                "400ms",
		envWorkerActionLease:                "45s",
		envWorkerLeaseRenew:                 "15s",
		envWorkerActionTimeout:              "50s",
		envInputPreparationTimeout:          "90s",
		envWorkerRetryDelay:                 "2s",
		envArtifactMaxBytes:                 "123456",
		envBase64ArtifactMaxBytes:           "12345",
		envBase64TotalMaxBytes:              "23456",
		envBase64InFlightMaxBytes:           "34567",
		envArtifactURLTTL:                   "25m",
		envObjectStoreDriver:                "s3",
		envObjectStoreRoot:                  "./var/objects",
		envObjectStoreEndpoint:              "https://objects.example",
		envObjectStorePublicEndpoint:        "https://cdn.objects.example",
		envObjectStoreBucket:                "media2api-test",
		envObjectStoreAccessKey:             "access-key",
		envObjectStoreSecretKey:             "secret-key",
		envObjectStoreSessionToken:          "session-token",
		envObjectStoreRegion:                "auto",
		envObjectStoreSecure:                "true",
		envObjectStorePathStyle:             "false",
		envProviderMasterKey:                base64.RawURLEncoding.EncodeToString([]byte("1234567890abcdef1234567890abcdef")),
		envProviderKeyVersion:               "key-2026",
		envProviderHTTPTimeout:              "75s",
		envProviderMaxRequestBytes:          "234567",
		envProviderMaxResponseBytes:         "345678",
		envWebhookBatch:                     "48",
		envWebhookConcurrency:               "6",
		envWebhookLease:                     "2m",
		envWebhookOperation:                 "4s",
		envWebhookHTTP:                      "3s",
		envWebhookPoll:                      "750ms",
		envWebhookMinBackoff:                "2s",
		envWebhookMaxBackoff:                "3m",
		envWebhookAttempts:                  "9",
		envWebhookMaxResponse:               "98765",
		envWebhookRequireHTTPS:              "false",
	}
	cfg, err := LoadConfig(nil, func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	})
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.DatabaseURL != values[envDatabaseURL] || cfg.DatabaseMaxConnections != 40 || cfg.DatabaseMinConnections != 4 || cfg.DatabaseConnectTimeout != 3*time.Second {
		t.Fatalf("database config = %+v", cfg)
	}
	if cfg.OperatorToken != values[envOperatorToken] || cfg.OperatorMaxInFlight != 23 {
		t.Fatalf("Operator config = token bytes %d max in flight %d", len(cfg.OperatorToken), cfg.OperatorMaxInFlight)
	}
	if cfg.NativeSyncWaitTimeout != 30*time.Second || cfg.NativeSyncPollMinInterval != 100*time.Millisecond || cfg.NativeSyncPollMaxInterval != 1500*time.Millisecond {
		t.Fatalf("Native Sync config = %+v", cfg)
	}
	if cfg.ClientTemplateRefreshInterval != 45*time.Second || cfg.ClientTemplateRefreshTimeout != 4*time.Second {
		t.Fatalf("Client Template refresh config = %+v", cfg)
	}
	if cfg.ProviderTemplateRefreshInterval != 50*time.Second || cfg.ProviderTemplateRefreshTimeout != 3*time.Second {
		t.Fatalf("Provider Template refresh config = %+v", cfg)
	}
	if cfg.IngressSessionTTL != 20*time.Minute || cfg.InputArtifactRetention != 48*time.Hour {
		t.Fatalf("Artifact Ingress config = %+v", cfg)
	}
	if cfg.OperatorUsageImageStagingMaxBytes != 1234567 {
		t.Fatalf("Operator usage image staging max bytes = %d", cfg.OperatorUsageImageStagingMaxBytes)
	}
	if string(cfg.ClientKeyPepper) != string(pepper) {
		t.Fatal("Client Key pepper was not decoded")
	}
	if cfg.RedisURL != values[envRedisURL] || cfg.RedisPoolSize != 40 || cfg.RedisMinIdleConnections != 4 || cfg.RedisConnectTimeout != 4*time.Second || cfg.RedisOperationTimeout != 1500*time.Millisecond {
		t.Fatalf("Redis config = %+v", cfg)
	}
	if cfg.SchedulerDomain != values[envSchedulerDomain] || cfg.SchedulerOutboxBatchSize != 64 || cfg.SchedulerRebuildBatchSize != 96 || cfg.SchedulerPollInterval != 100*time.Millisecond || cfg.SchedulerOutboxLease != 45*time.Second || cfg.SchedulerMaxDeliveryAttempts != 12 || cfg.SchedulerMinimumRetryBackoff != 500*time.Millisecond || cfg.SchedulerMaximumRetryBackoff != time.Minute {
		t.Fatalf("Scheduler config = %+v", cfg)
	}
	if cfg.ReconcilerBatchSize != 24 || cfg.ReconcilerConcurrency != 6 || cfg.ReconcilerLease != 40*time.Second || cfg.ReconcilerOperationTimeout != 3*time.Second || cfg.ReconcilerPollInterval != 750*time.Millisecond || cfg.ReconcilerMinimumRetryBackoff != 2*time.Second || cfg.ReconcilerMaximumRetryBackoff != 2*time.Minute {
		t.Fatalf("Reconciler config = %+v", cfg)
	}
	if cfg.FinalizationRepairBatchSize != 24 || cfg.FinalizationRepairConcurrency != 6 || cfg.FinalizationRepairLease != 40*time.Second || cfg.FinalizationRepairOperationTimeout != 3*time.Second || cfg.FinalizationRepairPollInterval != 750*time.Millisecond || cfg.FinalizationRepairMinimumRetryBackoff != 2*time.Second || cfg.FinalizationRepairMaximumRetryBackoff != 2*time.Minute || cfg.FinalizationRepairDiscoveryGrace != 12*time.Minute {
		t.Fatalf("Finalization Repair config = %+v", cfg)
	}
	if cfg.ArtifactCleanupBatchSize != 40 || cfg.ArtifactCleanupConcurrency != 5 || cfg.ArtifactCleanupLease != 3*time.Minute || cfg.ArtifactCleanupOperationTimeout != 4*time.Second || cfg.ArtifactCleanupPollInterval != 2*time.Second || cfg.ArtifactCleanupMinimumRetryBackoff != 3*time.Second || cfg.ArtifactCleanupMaximumRetryBackoff != 4*time.Minute || cfg.ArtifactCleanupDiscoveryGrace != 12*time.Minute {
		t.Fatalf("Artifact Cleanup config = %+v", cfg)
	}
	if cfg.WorkerReservePollInterval != 400*time.Millisecond || cfg.WorkerActionLease != 45*time.Second || cfg.WorkerLeaseRenewInterval != 15*time.Second || cfg.WorkerActionTimeout != 50*time.Second || cfg.InputPreparationTimeout != 90*time.Second || cfg.WorkerRetryDelay != 2*time.Second || cfg.ArtifactMaxObjectBytes != 123456 || cfg.Base64ArtifactMaxBytes != 12345 || cfg.Base64TotalMaxBytes != 23456 || cfg.Base64InFlightMaxBytes != 34567 || cfg.ArtifactURLTTL != 25*time.Minute || cfg.ObjectStoreDriver != "s3" || cfg.ObjectStoreRoot != "./var/objects" || cfg.ObjectStoreEndpoint != "https://objects.example" || cfg.ObjectStorePublicEndpoint != "https://cdn.objects.example" || cfg.ObjectStoreBucket != "media2api-test" || cfg.ObjectStoreAccessKey != "access-key" || cfg.ObjectStoreSecretKey != "secret-key" || cfg.ObjectStoreSessionToken != "session-token" || cfg.ObjectStoreRegion != "auto" || !cfg.ObjectStoreSecure || cfg.ObjectStorePathStyle {
		t.Fatalf("Worker and Artifact config = %+v", cfg)
	}
	if string(cfg.ProviderMasterKey) != "1234567890abcdef1234567890abcdef" || cfg.ProviderKeyVersion != "key-2026" || cfg.ProviderHTTPTimeout != 75*time.Second || cfg.ProviderMaxRequestBytes != 234567 || cfg.ProviderMaxResponseBytes != 345678 {
		t.Fatalf("Provider config = %+v", cfg)
	}
	if cfg.WebhookBatchSize != 48 || cfg.WebhookConcurrency != 6 || cfg.WebhookLease != 2*time.Minute || cfg.WebhookOperationTimeout != 4*time.Second || cfg.WebhookHTTPTimeout != 3*time.Second || cfg.WebhookPollInterval != 750*time.Millisecond || cfg.WebhookMinimumRetryBackoff != 2*time.Second || cfg.WebhookMaximumRetryBackoff != 3*time.Minute || cfg.WebhookMaxAttempts != 9 || cfg.WebhookMaxResponseBytes != 98765 || cfg.WebhookRequireHTTPS {
		t.Fatalf("Webhook config = %+v", cfg)
	}
}

func TestLoadConfigRejectsInvalidDatabaseSettings(t *testing.T) {
	t.Parallel()

	tests := []map[string]string{
		{envDBMaxConns: "0"},
		{envDBMinConns: "21"},
		{envDBConnect: "0s"},
		{envClientKeyPepper: "not-base64!"},
		{envClientKeyPepper: base64.RawURLEncoding.EncodeToString([]byte("too-short"))},
		{envOperatorMaxInFlight: "0"},
		{envOperatorMaxInFlight: "10001"},
		{envIngressSessionTTL: "0s"},
		{envIngressSessionTTL: "2h", envInputArtifactRetention: "1h"},
		{envNativeSyncWaitTimeout: "0s"},
		{envNativeSyncPollMin: "0s"},
		{envNativeSyncPollMin: "2s", envNativeSyncPollMax: "1s"},
		{envNativeSyncWaitTimeout: "1s", envNativeSyncPollMin: "1s"},
		{envClientTemplateRefreshInterval: "999ms"},
		{envClientTemplateRefreshTimeout: "99ms"},
		{envClientTemplateRefreshInterval: "1s", envClientTemplateRefreshTimeout: "2s"},
		{envProviderTemplateRefreshInterval: "999ms"},
		{envProviderTemplateRefreshTimeout: "99ms"},
		{envProviderTemplateRefreshInterval: "1s", envProviderTemplateRefreshTimeout: "2s"},
		{envRedisPoolSize: "0"},
		{envRedisMinIdle: "17"},
		{envRedisConnect: "0s"},
		{envRedisOperation: "0s"},
		{envSchedulerDomain: "img:000"},
		{envOutboxBatch: "0"},
		{envRebuildBatch: "1001"},
		{envSchedulerPoll: "0s"},
		{envOutboxLease: "0s"},
		{envOutboxAttempts: "0"},
		{envOutboxMinBackoff: "0s"},
		{envOutboxMinBackoff: "2s", envOutboxMaxBackoff: "1s"},
		{envReconcilerBatch: "0"},
		{envReconcilerConcurrency: "0"},
		{envReconcilerConcurrency: "33"},
		{envReconcilerLease: "0s"},
		{envReconcilerLease: "5s", envReconcilerOperation: "5s"},
		{envReconcilerPoll: "0s"},
		{envReconcilerBatch: "32", envReconcilerConcurrency: "1", envReconcilerLease: "45s", envReconcilerOperation: "2s"},
		{envReconcilerMinBackoff: "0s"},
		{envReconcilerMinBackoff: "2s", envReconcilerMaxBackoff: "1s"},
		{envFinalizationRepairBatch: "0"},
		{envFinalizationRepairConcurrency: "0"},
		{envFinalizationRepairConcurrency: "33"},
		{envFinalizationRepairLease: "0s"},
		{envFinalizationRepairLease: "5s", envFinalizationRepairOperation: "5s"},
		{envFinalizationRepairPoll: "0s"},
		{envFinalizationRepairBatch: "32", envFinalizationRepairConcurrency: "1", envFinalizationRepairLease: "45s", envFinalizationRepairOperation: "2s"},
		{envFinalizationRepairMinBackoff: "0s"},
		{envFinalizationRepairMinBackoff: "2s", envFinalizationRepairMaxBackoff: "1s"},
		{envFinalizationRepairDiscoveryGrace: "-1s"},
		{envArtifactCleanupBatch: "0"},
		{envArtifactCleanupConcurrency: "0"},
		{envArtifactCleanupConcurrency: "33"},
		{envArtifactCleanupLease: "0s"},
		{envArtifactCleanupLease: "5s", envArtifactCleanupOperation: "5s"},
		{envArtifactCleanupPoll: "0s"},
		{envArtifactCleanupBatch: "32", envArtifactCleanupConcurrency: "1", envArtifactCleanupLease: "45s", envArtifactCleanupOperation: "2s"},
		// Two cleanup waves each perform Prepare, Delete, and Complete. A
		// fifteen-second lease passes the old two-operation check, but 2.2s
		// per operation needs 15.4s for the actual three-operation schedule.
		{envArtifactCleanupBatch: "2", envArtifactCleanupConcurrency: "1", envArtifactCleanupLease: "15s", envArtifactCleanupOperation: "2200ms"},
		{envArtifactCleanupMinBackoff: "0s"},
		{envArtifactCleanupMinBackoff: "2s", envArtifactCleanupMaxBackoff: "1s"},
		{envArtifactCleanupDiscoveryGrace: "-1s"},
		{envWorkerReservePoll: "0s"},
		{envWorkerActionLease: "10s", envWorkerLeaseRenew: "10s"},
		{envWorkerActionTimeout: "0s"},
		{envInputPreparationTimeout: "0s"},
		{envWorkerRetryDelay: "0s"},
		{envArtifactMaxBytes: "0"},
		{envOperatorUsageImageStagingBytes: "0"},
		{envRole: "operator", envOperatorToken: "0123456789abcdef0123456789abcdef", envArtifactMaxBytes: "1000", envOperatorUsageImageStagingBytes: "999"},
		{envBase64ArtifactMaxBytes: "0"},
		{envBase64ArtifactMaxBytes: "20", envBase64TotalMaxBytes: "19"},
		{envBase64TotalMaxBytes: "20", envBase64InFlightMaxBytes: "19"},
		{envArtifactURLTTL: "0s"},
		{envArtifactURLTTL: "192h"},
		{envObjectStoreDriver: "unknown"},
		{envObjectStoreSecure: "sometimes"},
		{envObjectStorePathStyle: "sometimes"},
		{envObjectStoreDriver: "s3"},
		{envObjectStoreDriver: "s3", envObjectStoreEndpoint: "http://objects.example", envObjectStoreBucket: "media2api", envObjectStoreAccessKey: "access"},
		{envObjectStoreDriver: "s3", envObjectStoreEndpoint: "http://objects.example", envObjectStorePublicEndpoint: "http://cdn.example/private", envObjectStoreBucket: "media2api", envObjectStoreAccessKey: "access", envObjectStoreSecretKey: "secret"},
		{envProviderMasterKey: base64.RawURLEncoding.EncodeToString([]byte("too-short"))},
		{envProviderMasterKey: base64.RawURLEncoding.EncodeToString([]byte("1234567890abcdef1234567890abcdefEXTRA"))},
		{envProviderKeyVersion: "bad version"},
		{envProviderHTTPTimeout: "0s"},
		{envProviderMaxRequestBytes: "0"},
		{envProviderMaxResponseBytes: "0"},
		{envWebhookBatch: "0"},
		{envWebhookConcurrency: "0"},
		{envWebhookConcurrency: "65", envWebhookBatch: "64"},
		{envWebhookLease: "0s"},
		{envWebhookOperation: "0s"},
		{envWebhookHTTP: "4s", envWebhookOperation: "3s"},
		{envWebhookLease: "5s", envWebhookOperation: "1s", envWebhookBatch: "8", envWebhookConcurrency: "1"},
		{envWebhookPoll: "0s"},
		{envWebhookMinBackoff: "0s"},
		{envWebhookMinBackoff: "2s", envWebhookMaxBackoff: "1s"},
		{envWebhookAttempts: "0"},
		{envWebhookMaxResponse: "0"},
		{envWebhookRequireHTTPS: "sometimes"},
	}
	for index, values := range tests {
		values := values
		t.Run(fmt.Sprintf("case-%d", index), func(t *testing.T) {
			t.Parallel()
			_, err := LoadConfig(nil, func(key string) (string, bool) {
				value, ok := values[key]
				return value, ok
			})
			if err == nil {
				t.Fatalf("LoadConfig() accepted %v", values)
			}
		})
	}
}

func TestLoadConfigRequiresTokenOnlyForOperatorRole(t *testing.T) {
	t.Parallel()

	validToken := "0123456789abcdef0123456789abcdef"
	tests := []struct {
		name      string
		values    map[string]string
		wantError bool
	}{
		{name: "operator missing token", values: map[string]string{envRole: "operator"}, wantError: true},
		{name: "operator weak token", values: map[string]string{envRole: "operator", envOperatorToken: "too-short"}, wantError: true},
		{name: "operator token with whitespace", values: map[string]string{envRole: "operator", envOperatorToken: validToken + " "}, wantError: true},
		{name: "operator valid token", values: map[string]string{envRole: "operator", envOperatorToken: validToken, envOperatorMaxInFlight: "17"}},
		{name: "all without token", values: map[string]string{envRole: "all"}, wantError: true},
		{name: "all with token", values: map[string]string{envRole: "all", envOperatorToken: validToken}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cfg, err := LoadConfig(nil, func(key string) (string, bool) {
				value, ok := test.values[key]
				return value, ok
			})
			if test.wantError {
				if err == nil {
					t.Fatalf("LoadConfig() accepted %v", test.values)
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig() error = %v", err)
			}
			if cfg.Role.IncludesOperator() && cfg.OperatorToken != validToken {
				t.Fatalf("Operator config = token bytes %d max in flight %d", len(cfg.OperatorToken), cfg.OperatorMaxInFlight)
			}
		})
	}
}

func TestLoadConfigFlagsOverrideEnvironment(t *testing.T) {
	t.Parallel()

	values := map[string]string{
		envRole:            "worker",
		envHTTPAddress:     ":9000",
		envShutdownTimeout: "20s",
		envLogLevel:        "warn",
	}
	lookup := func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}

	cfg, err := LoadConfig([]string{
		"--role=api",
		"--http-addr=:7000",
		"--shutdown-timeout=5s",
		"--log-level=debug",
	}, lookup)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.Role != RoleAPI || cfg.HTTPAddress != ":7000" || cfg.ShutdownTimeout != 5*time.Second || cfg.LogLevel != slog.LevelDebug {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadConfigRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	tests := [][]string{
		{"--role=invalid"},
		{"--http-addr="},
		{"--shutdown-timeout=0s"},
		{"--log-level=verbose"},
		{"extra"},
	}
	for _, args := range tests {
		args := args
		t.Run(args[0], func(t *testing.T) {
			t.Parallel()
			if _, err := LoadConfig(args, nil); err == nil {
				t.Fatalf("LoadConfig(%v) expected an error", args)
			}
		})
	}
}
