package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactcleanup"
	"github.com/yukkcat/media2api/internal/clienttemplatecatalog"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/finalizationrepair"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/idgen"
	objectstoreplatform "github.com/yukkcat/media2api/internal/platform/objectstore"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	redisplatform "github.com/yukkcat/media2api/internal/platform/redis"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/pluginruntime"
	clientpluginin "github.com/yukkcat/media2api/internal/protocol/inbound/clientplugin"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providersecrets "github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/providertemplatecatalog"
	"github.com/yukkcat/media2api/internal/reconciliation"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/selfupdate"
	"github.com/yukkcat/media2api/internal/web"
	"github.com/yukkcat/media2api/internal/webhook"
	"github.com/yukkcat/media2api/internal/worker"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type Application struct {
	config                   Config
	logger                   *slog.Logger
	version                  string
	providerCatalog          providerbuiltin.RevisionCatalog
	clientCatalog            customin.Catalog
	trustedProviderRevisions []providerbuiltin.Revision
	trustedClientRoutes      []trustedClientRoute
	started                  bool
	progressStore            *redisplatform.ProgressStore
	systemSettingsStore      controlplane.SystemSettingsStore
	runtimeSettings          *controlplane.SystemSettingsRuntime
	egressFactory            *egress.Factory
	updateManager            *selfupdate.Manager
	restartRequested         chan struct{}
}

// TrustedClientRegistration describes one audited, process-local public
// Client Protocol. The route is held for the lifetime of the Application and
// is mounted only while the API role is being built; it is not a dynamic
// install or hot-reload mechanism.
type TrustedClientRegistration struct {
	Client *pluginbridge.Client
	Prefix string
	Config clientpluginin.HandlerOptions
}

type trustedClientRoute struct {
	client *pluginbridge.Client
	prefix string
	config clientpluginin.HandlerOptions
}

func New(config Config, logger *slog.Logger, version string) *Application {
	return &Application{config: config, logger: logger, version: version, providerCatalog: providerbuiltin.DefaultCatalog(), restartRequested: make(chan struct{}, 1)}
}

// NewWithTrustedProviders constructs an Application with audited, process-local
// Provider implementations registered before any database-backed Catalog is
// loaded. This is a startup seam, not a dynamic installer or hot-load API.
func NewWithTrustedProviders(config Config, logger *slog.Logger, version string, registrations ...pluginbridge.TrustedProviderRegistration) (*Application, error) {
	application := New(config, logger, version)
	for _, registration := range registrations {
		if err := application.RegisterTrustedProvider(registration); err != nil {
			return nil, err
		}
	}
	return application, nil
}

// NewWithTrustedClients constructs an Application with audited, process-local
// Client Protocol bridges registered before any API handler is built.
func NewWithTrustedClients(config Config, logger *slog.Logger, version string, registrations ...TrustedClientRegistration) (*Application, error) {
	application := New(config, logger, version)
	for _, registration := range registrations {
		if err := application.RegisterTrustedClient(registration); err != nil {
			return nil, err
		}
	}
	return application, nil
}

// RegisterTrustedProvider adds one audited public Provider to the immutable
// process-local revision set. It must be called before Run; database template
// refreshes retain this set so routing and execution cannot diverge.
func (a *Application) RegisterTrustedProvider(registration pluginbridge.TrustedProviderRegistration) error {
	if a == nil {
		return fmt.Errorf("Application is nil")
	}
	if a.started {
		return fmt.Errorf("trusted Providers must be registered before Application.Run")
	}
	revision, err := pluginbridge.NewTrustedRevision(registration)
	if err != nil {
		return fmt.Errorf("register trusted Provider: %w", err)
	}
	revisions := append(append([]providerbuiltin.Revision(nil), a.trustedProviderRevisions...), revision)
	catalog, err := providerbuiltin.NewCatalogWithTrustedRevisions(revisions...)
	if err != nil {
		return fmt.Errorf("build trusted Provider catalog: %w", err)
	}
	a.trustedProviderRevisions = revisions
	a.providerCatalog = catalog
	return nil
}

// RegisterTrustedClient adds one audited public Client Protocol bridge. It
// must be called before Run so every API replica starts from the same route
// declarations and exact Client identity.
func (a *Application) RegisterTrustedClient(registration TrustedClientRegistration) error {
	if a == nil {
		return fmt.Errorf("Application is nil")
	}
	if a.started {
		return fmt.Errorf("trusted Clients must be registered before Application.Run")
	}
	if registration.Client == nil {
		return fmt.Errorf("trusted Client bridge is required")
	}
	if registration.Client.Manifest().Lifecycle != publicplugin.LifecyclePublished {
		return fmt.Errorf("trusted Client Protocol must be published")
	}
	if err := clientpluginin.ValidatePrefix(registration.Prefix); err != nil {
		return err
	}
	for _, route := range a.trustedClientRoutes {
		if route.prefix == registration.Prefix || route.client.Manifest().Key.Equal(registration.Client.Manifest().Key) {
			return fmt.Errorf("duplicate trusted Client Protocol registration %q", registration.Prefix)
		}
	}
	a.trustedClientRoutes = append(a.trustedClientRoutes, trustedClientRoute{
		client: registration.Client,
		prefix: registration.Prefix,
		config: registration.Config,
	})
	return nil
}

func (a *Application) newObjectStore() (artifactapp.StagingStore, string, error) {
	store, err := objectstoreplatform.NewRouter(context.Background(), a.objectStoreConfig)
	if err != nil {
		return nil, "", fmt.Errorf("build Object Store router: %w", err)
	}
	// Input artifacts stay local; each completion selects its frozen output store.
	return store, "local", nil
}

func (a *Application) outboundEgress() *egress.Factory {
	if a.egressFactory != nil {
		return a.egressFactory
	}
	selector := egress.Selector{URL: func(ctx context.Context) (string, error) {
		if a.systemSettingsStore != nil {
			settings, err := a.systemSettingsStore.GetSystemSettings(ctx)
			if err != nil {
				return "", err
			}
			if settings.OutboundProxyConfigured && settings.OutboundProxyURL == "" {
				return "", fmt.Errorf("configured outbound proxy cannot be decrypted; check provider master key")
			}
			return settings.OutboundProxyURL, nil
		}
		if a.runtimeSettings != nil {
			if a.runtimeSettings.OutboundProxyConfigured && a.runtimeSettings.OutboundProxyURL == "" {
				return "", fmt.Errorf("configured outbound proxy cannot be decrypted; check provider master key")
			}
			return a.runtimeSettings.OutboundProxyURL, nil
		}
		return "", nil
	}}
	a.egressFactory = egress.NewFactory(selector)
	return a.egressFactory
}

// localPublicEndpoint is the API address serving /v1/media, independently of
// any S3/CDN public endpoint. An explicitly empty persisted value disables it.
func (a *Application) localPublicEndpoint(settings *controlplane.SystemSettingsRuntime) string {
	if settings != nil {
		return strings.TrimRight(strings.TrimSpace(settings.LocalPublicEndpoint), "/")
	}
	if driver := strings.ToLower(strings.TrimSpace(a.config.ObjectStoreDriver)); driver == "" || driver == "local" {
		return strings.TrimRight(strings.TrimSpace(a.config.ObjectStorePublicEndpoint), "/")
	}
	return ""
}

func (a *Application) objectStoreConfig(ctx context.Context) (objectstoreplatform.Config, error) {
	config := objectstoreplatform.Config{
		LocalRoot:       a.config.ObjectStoreRoot,
		LocalSigningKey: a.config.ClientKeyPepper,
	}
	if driver := strings.ToLower(strings.TrimSpace(a.config.ObjectStoreDriver)); driver != "" && driver != "local" {
		config.Profiles = map[string]objectstores3.Config{controlplane.EnvironmentStorageProfileID: {
			Endpoint:       a.config.ObjectStoreEndpoint,
			PublicEndpoint: a.config.ObjectStorePublicEndpoint,
			Bucket:         a.config.ObjectStoreBucket,
			AccessKey:      a.config.ObjectStoreAccessKey,
			SecretKey:      a.config.ObjectStoreSecretKey,
			SessionToken:   a.config.ObjectStoreSessionToken,
			Region:         a.config.ObjectStoreRegion,
			Secure:         a.config.ObjectStoreSecure,
			PathStyle:      a.config.ObjectStorePathStyle,
			Egress:         a.outboundEgress(),
		}}
	}
	settings := a.runtimeSettings
	if a.systemSettingsStore != nil {
		current, err := a.systemSettingsStore.GetSystemSettings(ctx)
		if err != nil {
			return config, err
		}
		settings = &current
	}
	config.LocalPublicEndpoint = a.localPublicEndpoint(settings)
	if settings != nil {
		if config.Profiles == nil {
			config.Profiles = make(map[string]objectstores3.Config, len(settings.StorageProfilesRuntime)+1)
		}
		for _, profile := range settings.StorageProfilesRuntime {
			if profile.ID == controlplane.EnvironmentStorageProfileID {
				return config, fmt.Errorf("persisted Object Store profile uses reserved environment id")
			}
			profileConfig := objectstores3.Config{
				Endpoint: profile.Endpoint, PublicEndpoint: profile.PublicEndpoint, Bucket: profile.Bucket,
				AccessKey: profile.AccessKey, SecretKey: profile.SecretKey, Region: profile.Region,
				Secure: profile.Secure, PathStyle: profile.PathStyle,
				Egress: a.outboundEgress(),
			}
			config.Profiles[profile.ID] = profileConfig
		}
	}
	return config, nil
}

func (a *Application) Run(ctx context.Context) error {
	if a == nil {
		return fmt.Errorf("Application is nil")
	}
	if a.started {
		return fmt.Errorf("Application.Run may only be called once")
	}
	a.started = true
	defer func() {
		if a.updateManager != nil {
			a.updateManager.Close()
		}
	}()
	a.logger.Info("starting Media2API", "role", a.config.Role, "version", a.version)
	defer a.logger.Info("Media2API stopped", "role", a.config.Role)

	for _, role := range a.config.Role.backgroundRoles() {
		if role != RoleScheduler && role != RoleWorker && role != RoleReconciler && role != RoleWebhook {
			a.logger.Info("background role is not implemented and will remain idle", "role", role)
		}
	}

	needsPostgres := a.config.Role.IncludesAPI() || a.config.Role.IncludesScheduler() || a.config.Role.IncludesWorker() || a.config.Role.IncludesReconciler() || a.config.Role.IncludesWebhook() || a.config.Role.IncludesOperator()
	if !needsPostgres {
		<-ctx.Done()
		return nil
	}
	if a.config.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required for role %q", a.config.Role)
	}
	if a.config.Role.IncludesAPI() && a.config.RedisURL == "" {
		return fmt.Errorf("REDIS_URL is required for the API role: live synchronous image delivery must use the same Redis as Workers")
	}
	pool, err := postgresplatform.OpenPool(ctx, a.config.DatabaseURL, postgresplatform.PoolConfig{
		MaxConnections:  a.config.DatabaseMaxConnections,
		MinConnections:  a.config.DatabaseMinConnections,
		ConnectTimeout:  a.config.DatabaseConnectTimeout,
		ApplicationName: "media2api-" + string(a.config.Role),
	})
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := postgresplatform.MigrateCompatibleSchema(ctx, pool); err != nil {
		return err
	}
	systemClock := clock.System{}
	// Storage and response delivery settings are shared by the API, Worker,
	// Reconciler and Operator roles. Load one cached snapshot before building
	// role handlers; writes refresh the repository cache for later requests.
	needsSystemSettings := a.config.Role.IncludesAPI() || a.config.Role.IncludesWorker() || a.config.Role.IncludesReconciler() || a.config.Role.IncludesOperator()
	if needsSystemSettings {
		if err := postgresplatform.CheckSystemSettingsSchema(ctx, pool); err != nil {
			return err
		}
		var settingsKeyring *providersecrets.Keyring
		if len(a.config.ProviderMasterKey) > 0 {
			settingsKeyring, err = providersecrets.NewSingleKeyring(a.config.ProviderKeyVersion, a.config.ProviderMasterKey)
			if err != nil {
				return fmt.Errorf("build system settings keyring: %w", err)
			}
		}
		settingsStore, settingsErr := postgresplatform.NewSystemSettingsRepository(pool, settingsKeyring, a.config.ProviderKeyVersion)
		if settingsErr != nil {
			return fmt.Errorf("build system settings repository: %w", settingsErr)
		}
		runtime, settingsErr := settingsStore.GetSystemSettings(ctx)
		if settingsErr != nil {
			return fmt.Errorf("load system settings: %w", settingsErr)
		}
		a.systemSettingsStore = settingsStore
		a.runtimeSettings = &runtime
	}
	var clientTemplateCatalogModule *clienttemplatecatalog.Module
	var providerTemplateCatalogModule *providertemplatecatalog.Module
	if a.config.Role.IncludesWorker() || a.config.Role.IncludesOperator() {
		if err := postgresplatform.CheckProtocolTemplateSchema(ctx, pool); err != nil {
			return err
		}
		templateRepository, err := postgresplatform.NewProtocolTemplateRepository(pool)
		if err != nil {
			return err
		}
		catalog, err := templateRepository.LoadCatalog(ctx)
		if err != nil {
			return fmt.Errorf("load Provider Protocol Catalog: %w", err)
		}
		providerTemplateCatalogModule, err = providertemplatecatalog.New(providertemplatecatalog.Config{
			RefreshInterval:  a.config.ProviderTemplateRefreshInterval,
			RefreshTimeout:   a.config.ProviderTemplateRefreshTimeout,
			TrustedRevisions: a.trustedProviderRevisions,
		}, catalog, templateRepository, a.logger)
		if err != nil {
			return fmt.Errorf("build Provider Template Catalog Module: %w", err)
		}
		a.providerCatalog = providerTemplateCatalogModule
	}
	if a.config.Role.IncludesAPI() || a.config.Role.IncludesOperator() {
		if err := postgresplatform.CheckClientProtocolTemplateSchema(ctx, pool); err != nil {
			return err
		}
	}
	if a.config.Role.IncludesAPI() {
		templateRepository, err := postgresplatform.NewClientProtocolTemplateRepository(pool)
		if err != nil {
			return err
		}
		clientCatalog, err := templateRepository.LoadCatalog(ctx)
		if err != nil {
			return fmt.Errorf("load Client Protocol Catalog: %w", err)
		}
		clientTemplateCatalogModule, err = clienttemplatecatalog.New(clienttemplatecatalog.Config{
			RefreshInterval: a.config.ClientTemplateRefreshInterval,
			RefreshTimeout:  a.config.ClientTemplateRefreshTimeout,
		}, clientCatalog, templateRepository, a.logger)
		if err != nil {
			return fmt.Errorf("build Client Template Catalog Module: %w", err)
		}
		a.clientCatalog = clientTemplateCatalogModule
	}
	if a.config.Role.IncludesAPI() || a.config.Role.IncludesWorker() {
		if err := postgresplatform.CheckInputPreparationSchema(ctx, pool); err != nil {
			return err
		}
	}
	if a.config.Role.IncludesWebhook() {
		if err := postgresplatform.CheckWebhookSchema(ctx, pool); err != nil {
			return err
		}
	}
	var apiHandler http.Handler
	var operatorHandler http.Handler
	// Live progress is shared across API and Worker replicas; it is a bounded
	// expiring cache and cannot change durable Job decisions.
	if (a.config.Role.IncludesAPI() || a.config.Role.IncludesWorker()) && a.config.RedisURL != "" {
		progressClient, progressErr := redisplatform.OpenClient(ctx, a.config.RedisURL, redisplatform.ClientConfig{
			PoolSize: a.config.RedisPoolSize, MinIdleConns: a.config.RedisMinIdleConnections,
			ConnectTimeout: a.config.RedisConnectTimeout, OperationTimeout: a.config.RedisOperationTimeout,
		})
		if progressErr != nil {
			return fmt.Errorf("build image progress cache: %w", progressErr)
		}
		defer func() { _ = progressClient.Close() }()
		a.progressStore, progressErr = redisplatform.NewProgressStore(progressClient, a.config.ProviderMaxResponseBytes)
		if progressErr != nil {
			return progressErr
		}
	}
	if a.config.Role.IncludesAPI() {
		if err := postgresplatform.CheckIntakeSchema(ctx, pool); err != nil {
			return err
		}
		if err := postgresplatform.CheckJobControlSchema(ctx, pool); err != nil {
			return err
		}
		if err := postgresplatform.CheckArtifactIngressSchema(ctx, pool); err != nil {
			return err
		}
		apiHandler, err = a.buildAPI(pool, systemClock)
		if err != nil {
			return err
		}
	}
	if a.config.Role.IncludesOperator() {
		if err := postgresplatform.CheckOperatorSchema(ctx, pool); err != nil {
			return err
		}
	}

	var projectionStore *redisplatform.ProjectionStore
	var providerHealthStore *redisplatform.ProviderHealthStore
	// Operator may read the scheduler's channel permit projection for its
	// read-only runtime card. Redis remains optional for an Operator-only
	// process; when configured, open the same projection store without starting
	// any scheduler responsibilities.
	needsSchedulingRedis := a.config.Role.IncludesScheduler() || a.config.Role.IncludesWorker() || a.config.Role.IncludesReconciler() || (a.config.Role.IncludesOperator() && a.config.RedisURL != "")
	// Dynamic health is an execution-time routing hint owned by Scheduler/Worker;
	// the read-only catalog and static simulator remain available when Redis is
	// rebuilding or unavailable.
	needsProviderHealth := a.config.Role.IncludesScheduler() || a.config.Role.IncludesWorker()
	needsRedis := needsSchedulingRedis || needsProviderHealth
	if needsRedis {
		if a.config.RedisURL == "" {
			return fmt.Errorf("REDIS_URL is required for the Scheduler, Worker, or Reconciler role")
		}
		redisClient, err := redisplatform.OpenClient(ctx, a.config.RedisURL, redisplatform.ClientConfig{
			PoolSize:         a.config.RedisPoolSize,
			MinIdleConns:     a.config.RedisMinIdleConnections,
			ConnectTimeout:   a.config.RedisConnectTimeout,
			OperationTimeout: a.config.RedisOperationTimeout,
		})
		if err != nil {
			return err
		}
		defer func() { _ = redisClient.Close() }()
		if needsSchedulingRedis {
			projectionStore, err = redisplatform.NewProjectionStore(redisClient)
			if err != nil {
				return err
			}
		}
		if needsProviderHealth {
			providerHealthStore, err = redisplatform.NewProviderHealthStore(redisClient, providerhealth.DefaultPolicy())
			if err != nil {
				return err
			}
		}
	}
	if a.config.Role.IncludesOperator() {
		if err := a.ensureBundledProtocolPackages(ctx, pool); err != nil {
			return fmt.Errorf("initialize bundled protocol packages: %w", err)
		}
		operatorHandler, err = a.buildOperator(ctx, pool, providerHealthStore, projectionStore)
		if err != nil {
			return err
		}
	}

	if a.config.Role.IncludesScheduler() || a.config.Role.IncludesWorker() {
		if err := postgresplatform.CheckSchedulingSchema(ctx, pool); err != nil {
			return err
		}
		if err := postgresplatform.CheckProviderHealthSchema(ctx, pool); err != nil {
			return err
		}
	}

	var dispatcher *scheduling.Dispatcher
	var healthDispatcher *providerhealth.Dispatcher
	if a.config.Role.IncludesScheduler() {
		outboxRepository, err := postgresplatform.NewOutboxRepository(pool)
		if err != nil {
			return err
		}
		generator := idgen.NewULIDGenerator(systemClock)
		owner, err := generator.New("scheduler")
		if err != nil {
			return fmt.Errorf("create Scheduler identity: %w", err)
		}
		coordinator, err := scheduling.NewRebuildCoordinator(scheduling.RebuildCoordinatorConfig{
			Domain:         a.config.SchedulerDomain,
			BatchSize:      a.config.SchedulerRebuildBatchSize,
			ReleaseTimeout: 5 * time.Second,
		}, projectionStore, outboxRepository, projectionStore, projectionStore, generator)
		if err != nil {
			return fmt.Errorf("build Scheduler rebuild coordinator: %w", err)
		}
		dispatcher, err = scheduling.NewDispatcher(scheduling.DispatcherConfig{
			Owner:          owner,
			Domain:         a.config.SchedulerDomain,
			BatchSize:      a.config.SchedulerOutboxBatchSize,
			Lease:          a.config.SchedulerOutboxLease,
			MaxAttempts:    a.config.SchedulerMaxDeliveryAttempts,
			PollInterval:   a.config.SchedulerPollInterval,
			MinimumBackoff: a.config.SchedulerMinimumRetryBackoff,
			MaximumBackoff: a.config.SchedulerMaximumRetryBackoff,
		}, outboxRepository, projectionStore, coordinator, a.logger)
		if err != nil {
			return fmt.Errorf("build Outbox dispatcher: %w", err)
		}
		healthRepository, err := postgresplatform.NewProviderHealthRepository(pool)
		if err != nil {
			return err
		}
		healthOwner, err := generator.New("provider-health")
		if err != nil {
			return fmt.Errorf("create Provider Health dispatcher identity: %w", err)
		}
		healthPolicy := providerhealth.DefaultPolicy()
		healthCoordinator, err := providerhealth.NewRebuildCoordinator(
			providerhealth.DefaultRebuildCoordinatorConfig(healthPolicy),
			providerHealthStore,
			healthRepository,
			generator,
			systemClock,
		)
		if err != nil {
			return fmt.Errorf("build Provider Health rebuild coordinator: %w", err)
		}
		healthDispatcher, err = providerhealth.NewDispatcher(
			providerhealth.DefaultDispatcherConfig(healthOwner),
			healthRepository,
			providerHealthStore,
			healthCoordinator,
			a.logger,
		)
		if err != nil {
			return fmt.Errorf("build Provider Health dispatcher: %w", err)
		}
	}

	var executionWorker *worker.Worker
	if a.config.Role.IncludesWorker() {
		if err := postgresplatform.CheckExecutionSchema(ctx, pool); err != nil {
			return err
		}
		if err := postgresplatform.CheckArtifactSchema(ctx, pool); err != nil {
			return err
		}
		executionWorker, err = a.buildWorker(pool, projectionStore, providerHealthStore, systemClock)
		if err != nil {
			return err
		}
		if len(a.config.ProviderMasterKey) == 0 {
			a.logger.Warn("Worker started without a provider master key; unresolved routes will be delayed", "domain", a.config.SchedulerDomain)
		}
	}

	var reconciliationModule *reconciliation.Module
	if a.config.Role.IncludesReconciler() {
		if err := postgresplatform.CheckReconciliationSchema(ctx, pool); err != nil {
			return err
		}
		if err := postgresplatform.CheckFinalizationRepairSchema(ctx, pool); err != nil {
			return err
		}
		if err := postgresplatform.CheckArtifactCleanupSchema(ctx, pool); err != nil {
			return err
		}
		repository, err := postgresplatform.NewReconciliationRepository(pool)
		if err != nil {
			return err
		}
		owner, err := idgen.NewULIDGenerator(systemClock).New("reconciler")
		if err != nil {
			return fmt.Errorf("create Reconciler identity: %w", err)
		}
		reconciliationModule, err = reconciliation.NewModule(reconciliation.Config{
			Owner:            owner,
			Domain:           a.config.SchedulerDomain,
			BatchSize:        a.config.ReconcilerBatchSize,
			Concurrency:      a.config.ReconcilerConcurrency,
			Lease:            a.config.ReconcilerLease,
			OperationTimeout: a.config.ReconcilerOperationTimeout,
			PollInterval:     a.config.ReconcilerPollInterval,
			MinimumBackoff:   a.config.ReconcilerMinimumRetryBackoff,
			MaximumBackoff:   a.config.ReconcilerMaximumRetryBackoff,
		}, repository, projectionStore, a.logger)
		if err != nil {
			return fmt.Errorf("build Reconciliation Module: %w", err)
		}
	}

	var finalizationRepairModule *finalizationrepair.Module
	if a.config.Role.IncludesReconciler() {
		repairRepository, err := postgresplatform.NewFinalizationRepairRepository(pool, postgresplatform.FinalizationRepairRepositoryConfig{})
		if err != nil {
			return err
		}
		owner, err := idgen.NewULIDGenerator(systemClock).New("finalization-repair")
		if err != nil {
			return fmt.Errorf("create Finalization Repair identity: %w", err)
		}
		finalizationRepairModule, err = finalizationrepair.NewModule(finalizationrepair.Config{
			Owner:            owner,
			BatchSize:        a.config.FinalizationRepairBatchSize,
			Concurrency:      a.config.FinalizationRepairConcurrency,
			Lease:            a.config.FinalizationRepairLease,
			OperationTimeout: a.config.FinalizationRepairOperationTimeout,
			PollInterval:     a.config.FinalizationRepairPollInterval,
			MinimumBackoff:   a.config.FinalizationRepairMinimumRetryBackoff,
			MaximumBackoff:   a.config.FinalizationRepairMaximumRetryBackoff,
			DiscoveryGrace:   a.config.FinalizationRepairDiscoveryGrace,
		}, repairRepository, idgen.NewULIDGenerator(systemClock), systemClock, a.logger)
		if err != nil {
			return fmt.Errorf("build Finalization Repair Module: %w", err)
		}
	}

	var artifactCleanupModule *artifactcleanup.Module
	if a.config.Role.IncludesReconciler() {
		objectStore, storeName, err := a.newObjectStore()
		if err != nil {
			return err
		}
		cleanupRepository, err := postgresplatform.NewArtifactCleanupRepository(pool, postgresplatform.ArtifactCleanupRepositoryConfig{})
		if err != nil {
			return err
		}
		owner, err := idgen.NewULIDGenerator(systemClock).New("cleanup")
		if err != nil {
			return fmt.Errorf("create Artifact Cleanup identity: %w", err)
		}
		artifactCleanupModule, err = artifactcleanup.NewModule(artifactcleanup.Config{
			Owner:            owner,
			StoreName:        storeName,
			BatchSize:        a.config.ArtifactCleanupBatchSize,
			Concurrency:      a.config.ArtifactCleanupConcurrency,
			Lease:            a.config.ArtifactCleanupLease,
			OperationTimeout: a.config.ArtifactCleanupOperationTimeout,
			PollInterval:     a.config.ArtifactCleanupPollInterval,
			MinimumBackoff:   a.config.ArtifactCleanupMinimumRetryBackoff,
			MaximumBackoff:   a.config.ArtifactCleanupMaximumRetryBackoff,
			DiscoveryGrace:   a.config.ArtifactCleanupDiscoveryGrace,
		}, cleanupRepository, objectStore, idgen.NewULIDGenerator(systemClock), systemClock, a.logger)
		if err != nil {
			return fmt.Errorf("build Artifact Cleanup Module: %w", err)
		}
	}

	var webhookModule *webhook.Module
	if a.config.Role.IncludesWebhook() {
		repository, err := postgresplatform.NewWebhookDeliveryRepository(pool)
		if err != nil {
			return err
		}
		owner, err := idgen.NewULIDGenerator(systemClock).New("webhook")
		if err != nil {
			return fmt.Errorf("create Webhook identity: %w", err)
		}
		secretResolver, err := webhook.NewEnvSecretResolver(webhook.DefaultSecretEnvPrefix)
		if err != nil {
			return fmt.Errorf("build Webhook Secret Resolver: %w", err)
		}
		sender, err := webhook.NewHTTPSender(webhook.HTTPSenderConfig{
			HTTPTimeout:      a.config.WebhookHTTPTimeout,
			MaxResponseBytes: a.config.WebhookMaxResponseBytes,
			RequireHTTPS:     a.config.WebhookRequireHTTPS,
			UserAgent:        "media2api/webhook",
			Clock:            systemClock,
			Egress:           a.outboundEgress(),
		})
		if err != nil {
			return fmt.Errorf("build Webhook sender: %w", err)
		}
		webhookModule, err = webhook.NewModule(webhook.Config{
			Owner:            owner,
			BatchSize:        a.config.WebhookBatchSize,
			Concurrency:      a.config.WebhookConcurrency,
			Lease:            a.config.WebhookLease,
			OperationTimeout: a.config.WebhookOperationTimeout,
			HTTPTimeout:      a.config.WebhookHTTPTimeout,
			PollInterval:     a.config.WebhookPollInterval,
			MinimumBackoff:   a.config.WebhookMinimumRetryBackoff,
			MaximumBackoff:   a.config.WebhookMaximumRetryBackoff,
			MaxAttempts:      a.config.WebhookMaxAttempts,
			MaxResponseBytes: a.config.WebhookMaxResponseBytes,
			RequireHTTPS:     a.config.WebhookRequireHTTPS,
		}, repository, secretResolver, sender, a.logger)
		if err != nil {
			return fmt.Errorf("build Webhook Module: %w", err)
		}
	}

	readiness := runtimeReadiness(pool, projectionStore, providerHealthStore, a.config.SchedulerDomain)
	var server *httpserver.Server
	if a.config.Role == RoleAll || a.config.Role == RoleOperator {
		routes := httpserver.Routes{API: apiHandler, Operator: operatorHandler}
		if a.config.Role == RoleAll {
			routes.Web = web.Handler()
		}
		server = httpserver.NewApplication(a.config.HTTPAddress, a.config.ShutdownTimeout, a.logger, a.version, routes, readiness)
	} else {
		server = httpserver.New(a.config.HTTPAddress, a.config.ShutdownTimeout, a.logger, a.version, apiHandler, readiness)
	}
	group, groupContext := errgroup.WithContext(ctx)
	if a.config.Role.IncludesAPI() || a.config.Role.IncludesWorker() {
		roles := []string{}
		if a.config.Role.IncludesAPI() {
			roles = append(roles, "api")
		}
		if a.config.Role.IncludesWorker() {
			roles = append(roles, "worker")
		}
		reporter, err := pluginruntime.NewReporter(postgresplatform.NewPluginRuntimeRepository(pool), roles, a.version, a.runtimeEntries, a.logger)
		if err != nil {
			return fmt.Errorf("build plugin runtime reporter: %w", err)
		}
		group.Go(func() error { return reporter.Run(groupContext) })
	}
	group.Go(func() error {
		select {
		case <-groupContext.Done():
			return nil
		case <-a.restartRequested:
			return selfupdate.ErrRestartRequested
		}
	})
	group.Go(func() error { return server.Run(groupContext) })
	if clientTemplateCatalogModule != nil {
		group.Go(func() error { return clientTemplateCatalogModule.Run(groupContext) })
	}
	if providerTemplateCatalogModule != nil {
		group.Go(func() error { return providerTemplateCatalogModule.Run(groupContext) })
	}
	if dispatcher != nil {
		group.Go(func() error { return dispatcher.Run(groupContext) })
	}
	if healthDispatcher != nil {
		group.Go(func() error { return healthDispatcher.Run(groupContext) })
	}
	if executionWorker != nil {
		group.Go(func() error { return executionWorker.Run(groupContext) })
	}
	if reconciliationModule != nil {
		group.Go(func() error { return reconciliationModule.Run(groupContext) })
	}
	if artifactCleanupModule != nil {
		group.Go(func() error { return artifactCleanupModule.Run(groupContext) })
	}
	if finalizationRepairModule != nil {
		group.Go(func() error { return finalizationRepairModule.Run(groupContext) })
	}
	if webhookModule != nil {
		group.Go(func() error { return webhookModule.Run(groupContext) })
	}
	err = group.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func runtimeReadiness(
	pool *pgxpool.Pool,
	projections *redisplatform.ProjectionStore,
	providerHealth *redisplatform.ProviderHealthStore,
	domain string,
) httpserver.Readiness {
	return func(requestContext context.Context) error {
		checkContext, cancel := context.WithTimeout(requestContext, time.Second)
		defer cancel()
		if err := pool.Ping(checkContext); err != nil {
			return err
		}
		if projections == nil {
			if providerHealth == nil {
				return nil
			}
		} else {
			if err := projections.Ping(checkContext); err != nil {
				return err
			}
			epoch, exists, err := projections.ReadEpoch(checkContext, domain)
			if err != nil {
				return err
			}
			if !exists || !epoch.Ready() {
				return fmt.Errorf("Scheduler epoch is not ready")
			}
		}
		if providerHealth != nil {
			epoch, exists, err := providerHealth.ReadEpoch(checkContext)
			if err != nil {
				return err
			}
			if !exists || !epoch.Ready() {
				return fmt.Errorf("Provider Health epoch is not ready")
			}
		}
		return nil
	}
}
