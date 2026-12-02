package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/sync/errgroup"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactcleanup"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/clienttemplatecatalog"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/finalizationrepair"
	"github.com/yukkcat/media2api/internal/httpserver"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/inputprep"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	objectstoreplatform "github.com/yukkcat/media2api/internal/platform/objectstore"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	redisplatform "github.com/yukkcat/media2api/internal/platform/redis"
	"github.com/yukkcat/media2api/internal/pluginbridge"
	"github.com/yukkcat/media2api/internal/pluginruntime"
	artifactingressin "github.com/yukkcat/media2api/internal/protocol/inbound/artifactingress"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	clientpluginin "github.com/yukkcat/media2api/internal/protocol/inbound/clientplugin"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	jsonimagein "github.com/yukkcat/media2api/internal/protocol/inbound/jsonimage"
	mediain "github.com/yukkcat/media2api/internal/protocol/inbound/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	platformimagein "github.com/yukkcat/media2api/internal/protocol/inbound/platformimage"
	inboundregistry "github.com/yukkcat/media2api/internal/protocol/inbound/registry"
	unifiedasyncin "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providerhttp "github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
	"github.com/yukkcat/media2api/internal/provider/modeldiscovery"
	providersecrets "github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/providertemplatecatalog"
	"github.com/yukkcat/media2api/internal/reconciliation"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/selfupdate"
	"github.com/yukkcat/media2api/internal/updatecheck"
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

func (a *Application) buildWorker(
	pool *pgxpool.Pool,
	projections *redisplatform.ProjectionStore,
	providerHealth providerhealth.Reader,
	systemClock clock.Clock,
) (*worker.Worker, error) {
	if projections == nil {
		return nil, fmt.Errorf("Redis Projection Store is required for Worker")
	}
	if providerHealth == nil {
		return nil, fmt.Errorf("Provider Health Reader is required for Worker")
	}
	catalog := a.providerCatalog
	if catalog == nil {
		catalog = providerbuiltin.DefaultCatalog()
	}
	executionRepository, err := postgresplatform.NewExecutionRepository(pool, postgresplatform.ExecutionRepositoryConfig{
		Catalog:        catalog,
		ProviderHealth: providerHealth,
		CapacityReader: projections,
		MediaDefaults:  a.mediaDefaultsResolver(),
	})
	if err != nil {
		return nil, err
	}
	artifactRepository, err := postgresplatform.NewArtifactRepository(pool, postgresplatform.ArtifactRepositoryConfig{})
	if err != nil {
		return nil, err
	}
	objectStore, storeName, err := a.newObjectStore()
	if err != nil {
		return nil, err
	}
	validator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{
		MaxPixels:    100_000_000,
		MaxDimension: 16_384,
	})
	if err != nil {
		return nil, err
	}
	generator := idgen.NewULIDGenerator(systemClock)
	inputPreparationRepository, err := postgresplatform.NewInputPreparationRepository(
		pool,
		postgresplatform.InputPreparationRepositoryConfig{},
	)
	if err != nil {
		return nil, err
	}
	inputFetcher, err := a.newRemoteImageReader(a.config.ArtifactMaxObjectBytes)
	if err != nil {
		return nil, fmt.Errorf("build Input Artifact fetcher: %w", err)
	}
	inputPreparationModule, err := inputprep.NewModule(
		inputPreparationRepository,
		objectStore,
		inputFetcher,
		validator,
		generator,
		systemClock,
		inputprep.Config{
			StoreName:          storeName,
			MaxObjectBytes:     a.config.ArtifactMaxObjectBytes,
			RetryDelay:         a.config.WorkerRetryDelay,
			PersistenceTimeout: a.effectiveUploadTimeout(),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("build Input Preparation Module: %w", err)
	}
	processor, err := artifactapp.NewProcessor(
		artifactRepository,
		objectStore,
		inputFetcher,
		validator,
		generator,
		systemClock,
		artifactapp.ProcessorConfig{
			TransientOutputs:         a.progressStore,
			StoreName:                storeName,
			MaxObjectBytes:           a.config.ArtifactMaxObjectBytes,
			SourceAcquisitionTimeout: a.config.WorkerActionTimeout,
			PersistenceTimeout:       a.effectiveUploadTimeout(),
		},
	)
	if err != nil {
		return nil, err
	}
	providerExchangeRepository, err := postgresplatform.NewUsageProviderHTTPExchangeRepository(pool)
	if err != nil {
		return nil, fmt.Errorf("build Usage Provider HTTP exchange repository: %w", err)
	}
	module, err := execution.NewModule(
		executionRepository,
		generator,
		systemClock,
		execution.DefaultModuleConfig(),
		execution.WithCompletionProcessor(processor),
		execution.WithProviderHTTPExchangeRecorder(providerExchangeRepository),
	)
	if err != nil {
		return nil, err
	}
	var keyring *providersecrets.Keyring
	if len(a.config.ProviderMasterKey) > 0 {
		keyring, err = providersecrets.NewSingleKeyring(a.config.ProviderKeyVersion, a.config.ProviderMasterKey)
		if err != nil {
			return nil, fmt.Errorf("build provider credential keyring: %w", err)
		}
	}
	providerHTTP, err := providerhttp.New(providerhttp.Config{
		Timeout:          a.config.ProviderHTTPTimeout,
		MaxRequestBytes:  a.config.ProviderMaxRequestBytes,
		MaxResponseBytes: a.config.ProviderMaxResponseBytes,
		UserAgent:        "media2api/provider",
		Egress:           a.outboundEgress(),
	})
	if err != nil {
		return nil, fmt.Errorf("build provider HTTP client: %w", err)
	}
	inputResolver, err := postgresplatform.NewInputArtifactResolver(pool, postgresplatform.InputArtifactResolverConfig{
		StoreName: storeName,
		Store:     objectStore,
		MaxBytes:  a.config.ArtifactMaxObjectBytes,
		Clock:     systemClock,
	})
	if err != nil {
		return nil, fmt.Errorf("build provider Input Artifact resolver: %w", err)
	}
	providerResolver, err := postgresplatform.NewProviderResolver(pool, postgresplatform.ProviderResolverConfig{
		ProgressSink:   a.progressStore,
		Keyring:        keyring,
		HTTP:           providerHTTP,
		InputResolver:  inputResolver,
		Catalog:        catalog,
		MaxInputBytes:  a.config.ProviderMaxRequestBytes,
		MaxOutputBytes: a.config.ProviderMaxResponseBytes,
		Egress:         a.outboundEgress(),
	})
	if err != nil {
		return nil, fmt.Errorf("build provider resolver: %w", err)
	}
	return worker.New(worker.Config{
		Domain:                  a.config.SchedulerDomain,
		ReservePolicy:           scheduling.ReservationPolicy{LeaseDuration: a.config.WorkerActionLease, MaximumStaleItems: 32, MaximumExpiredLeases: 32, MaximumDelayedPromotes: 64, MaximumHighPriorityRun: 4},
		ReservePollInterval:     a.config.WorkerReservePollInterval,
		LeaseRenewInterval:      a.config.WorkerLeaseRenewInterval,
		ActionTimeout:           a.config.WorkerActionTimeout,
		InputPreparationTimeout: a.config.InputPreparationTimeout,
		RetryDelay:              a.config.WorkerRetryDelay,
	}, worker.Dependencies{
		Queue:            projections,
		Permits:          projections,
		Execution:        module,
		InputPreparation: inputPreparationModule,
		Providers:        providerResolver,
		Clock:            systemClock,
		Logger:           a.logger,
	})
}

func (a *Application) buildAPI(pool *pgxpool.Pool, systemClock clock.Clock) (http.Handler, error) {
	repository, err := postgresplatform.NewIntakeRepository(pool, postgresplatform.IntakeRepositoryConfig{})
	if err != nil {
		return nil, err
	}
	intakeModule, err := intake.NewModule(repository, idgen.NewULIDGenerator(systemClock), systemClock)
	if err != nil {
		return nil, err
	}
	jobRepository, err := postgresplatform.NewJobControlRepository(pool, postgresplatform.JobControlRepositoryConfig{})
	if err != nil {
		return nil, err
	}
	objectStore, storeName, err := a.newObjectStore()
	if err != nil {
		return nil, err
	}
	var urlSigner artifactapp.URLSigner
	if candidate, ok := objectStore.(artifactapp.URLSigner); ok {
		urlSigner = candidate
	}
	ingressValidator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{MaxPixels: 100_000_000, MaxDimension: 16_384})
	if err != nil {
		return nil, err
	}
	projectionFetcher, err := a.newRemoteImageReader(min(a.config.Base64ArtifactMaxBytes, a.config.ArtifactMaxObjectBytes))
	if err != nil {
		return nil, err
	}
	jobModule, err := jobcontrol.NewModule(
		jobRepository,
		objectStore,
		idgen.NewULIDGenerator(systemClock),
		systemClock,
		jobcontrol.Config{
			ObjectStoreName:        storeName,
			ExternalImages:         projectionFetcher,
			ImageValidator:         ingressValidator,
			URLSigner:              urlSigner,
			SignedURLTTL:           a.effectiveArtifactURLTTL(),
			SignedURLTTLResolver:   a.signedURLTTLResolver(),
			MaxBase64ArtifactBytes: a.config.Base64ArtifactMaxBytes,
			MaxBase64TotalBytes:    a.config.Base64TotalMaxBytes,
			MaxBase64InFlightBytes: a.config.Base64InFlightMaxBytes,
		},
	)
	if err != nil {
		return nil, err
	}
	authenticator, err := postgresplatform.NewClientKeyAuthenticator(pool, a.config.ClientKeyPepper)
	if err != nil {
		return nil, err
	}
	ingressRepository, err := postgresplatform.NewArtifactIngressRepository(pool, postgresplatform.ArtifactIngressRepositoryConfig{})
	if err != nil {
		return nil, err
	}
	ingressModule, err := artifactingress.NewModule(
		ingressRepository,
		objectStore,
		ingressValidator,
		idgen.NewULIDGenerator(systemClock),
		systemClock,
		artifactingress.Config{
			StoreName: storeName, RawMaxBytes: a.config.ArtifactMaxObjectBytes,
			Base64MaxBytes: a.config.Base64ArtifactMaxBytes, SessionTTL: a.config.IngressSessionTTL,
			ArtifactRetention: a.config.InputArtifactRetention, PersistenceTimeout: a.effectiveUploadTimeout(),
		},
	)
	if err != nil {
		return nil, err
	}
	// Image APIs accept work without a process-local request-count gate. Byte
	// admission below remains in place to bound decoded request memory.
	ingressAdmission, err := clienthttp.NewAdmission(0)
	if err != nil {
		return nil, fmt.Errorf("build Artifact Ingress admission: %w", err)
	}
	ingressHandler, err := artifactingressin.NewHandler(ingressModule, authenticator, a.logger, artifactingressin.HandlerOptions{
		MaxContentBodyBytes: ingressContentBodyLimit(a.config.ArtifactMaxObjectBytes),
		Admission:           ingressAdmission,
	})
	if err != nil {
		return nil, fmt.Errorf("build Artifact Ingress Adapter: %w", err)
	}
	admission, err := clienthttp.NewAdmission(0)
	if err != nil {
		return nil, fmt.Errorf("build shared Client Protocol admission: %w", err)
	}
	bodyAdmission, err := clienthttp.NewBodyAdmission(a.config.Base64InFlightMaxBytes, ingressContentBodyLimit(a.config.Base64TotalMaxBytes))
	if err != nil {
		return nil, fmt.Errorf("build shared Client Protocol body admission: %w", err)
	}
	unifiedAsyncHandler, err := unifiedasyncin.NewHandler(intakeModule, jobModule, authenticator, a.logger, unifiedasyncin.HandlerOptions{
		BodyAdmission:               bodyAdmission,
		Admission:                   admission,
		MaxRequestBodyInFlightBytes: a.config.Base64InFlightMaxBytes,
		InputIngress:                ingressModule,
		EnableURLPreparation:        true,
		MaxInlineArtifactBytes:      a.config.Base64ArtifactMaxBytes,
		MaxInlineTotalBytes:         a.config.Base64TotalMaxBytes,
		MaxInlineInFlightBytes:      a.config.Base64InFlightMaxBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("build Unified Async Adapter: %w", err)
	}
	waiter, err := nativebridge.New(jobModule, nativebridge.Config{
		TransientOutputs:        a.progressStore,
		MaxTransientOutputBytes: (a.config.Base64TotalMaxBytes+2)/3*4 + (1 << 20),
		Progress:                a.progressStore,
		Timeout:                 a.config.NativeSyncWaitTimeout,
		MinimumPollInterval:     a.config.NativeSyncPollMinInterval,
		MaximumPollInterval:     a.config.NativeSyncPollMaxInterval,
	})
	if err != nil {
		return nil, fmt.Errorf("build Native Protocol Bridge: %w", err)
	}
	openAIImagesHandler, err := openaiin.NewHandler(intakeModule, jobModule, waiter, authenticator, a.logger, openaiin.HandlerOptions{
		BodyAdmission:            bodyAdmission,
		MaxRequestBodyBytes:      1 << 20,
		Admission:                admission,
		InputIngress:             ingressModule,
		MaxEditRequestBodyBytes:  ingressContentBodyLimit(a.config.Base64TotalMaxBytes),
		MaxEditBodyInFlightBytes: a.config.Base64InFlightMaxBytes,
		MaxEditArtifactBytes:     a.config.Base64ArtifactMaxBytes,
		MaxEditTotalBytes:        a.config.Base64TotalMaxBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("build OpenAI Images Adapter: %w", err)
	}
	geminiImagesHandler, err := geminiin.NewHandler(intakeModule, jobModule, waiter, authenticator, a.logger, geminiin.HandlerOptions{
		BodyAdmission:               bodyAdmission,
		MaxRequestBodyBytes:         ingressContentBodyLimit(a.config.Base64TotalMaxBytes),
		Admission:                   admission,
		MaxRequestBodyInFlightBytes: a.config.Base64InFlightMaxBytes,
		InputIngress:                ingressModule,
		MaxInlineArtifactBytes:      a.config.Base64ArtifactMaxBytes,
		MaxInlineTotalBytes:         a.config.Base64TotalMaxBytes,
	})
	if err != nil {
		return nil, fmt.Errorf("build Gemini Images Adapter: %w", err)
	}
	// Client Protocol templates are deliberately kept in their own catalog.
	// API startup loads the PostgreSQL-backed catalog; a nil catalog is only a
	// construction-time fallback for unit tests and remains empty/fail-closed.
	clientTemplateCatalog := a.clientCatalog
	if clientTemplateCatalog == nil {
		clientTemplateCatalog, err = customin.NewMemoryCatalog()
		if err != nil {
			return nil, fmt.Errorf("build Client Template catalog: %w", err)
		}
	}
	customHandler, err := customin.NewHandler(intakeModule, jobModule, waiter, clientTemplateCatalog, authenticator, a.logger, customin.HandlerOptions{
		BodyAdmission:               bodyAdmission,
		MaxRequestBodyBytes:         1 << 20,
		MaxRequestBodyInFlightBytes: a.config.Base64InFlightMaxBytes,
		Admission:                   admission,
	})
	if err != nil {
		return nil, fmt.Errorf("build Custom Client Protocol Adapter: %w", err)
	}
	platformImagesHandler, err := platformimagein.NewHandler(intakeModule, jobModule, waiter, authenticator, a.logger, platformimagein.Options{
		BodyAdmission: bodyAdmission, Admission: admission, InputIngress: ingressModule,
		// The platform protocol accepts JSON reference_images in URL, data URL,
		// and raw Base64 forms. Keep the request envelope limit aligned with the
		// configured aggregate artifact limit; the previous fixed 1 MiB cap made
		// the documented Base64 reference-image form unusable for normal images.
		MaxBodyBytes: ingressContentBodyLimit(a.config.Base64TotalMaxBytes), MaxBodyInFlightBytes: a.config.Base64InFlightMaxBytes,
		MaxArtifactBytes: a.config.Base64ArtifactMaxBytes, MaxTotalBytes: a.config.Base64TotalMaxBytes,
		DeliveryPolicy: platformimagein.DeliveryPolicyRequest,
	})
	if err != nil {
		return nil, fmt.Errorf("build OpenAI Images platform adapter: %w", err)
	}
	// OpenAI Images and Media2API Images intentionally share the public
	// /v1/images/* entry point. The router selects the adapter from the Client
	// Key policy; no /v1/platform URL is exposed to callers.
	sharedImageHandler, err := newImageProtocolRouter(openAIImagesHandler, platformImagesHandler, authenticator, a.logger)
	if err != nil {
		return nil, fmt.Errorf("build shared image protocol router: %w", err)
	}
	trustedRoutes := make([]inboundregistry.Plugin, 0, len(a.trustedClientRoutes))
	for _, v := range jsonimage.Vendors() {
		handler, err := jsonimagein.NewHandler(v, intakeModule, jobModule, waiter, authenticator, a.logger, jsonimagein.Options{
			BodyAdmission: bodyAdmission,
			Admission:     admission, InputIngress: ingressModule, MaxBodyBytes: ingressContentBodyLimit(a.config.Base64TotalMaxBytes),
			MaxBodyInFlightBytes: a.config.Base64InFlightMaxBytes, MaxArtifactBytes: a.config.Base64ArtifactMaxBytes, MaxTotalBytes: a.config.Base64TotalMaxBytes,
		})
		if err != nil {
			return nil, fmt.Errorf("build %s client: %w", v, err)
		}
		for _, declaration := range builtinClientProtocolDeclarations() {
			if declaration.manifest.Key.ID == string(v) {
				trustedRoutes = append(trustedRoutes, declaration.bind(handler))
				break
			}
		}
	}
	for _, registration := range a.trustedClientRoutes {
		trustedOptions := trustedClientHandlerOptions(registration, admission)
		trustedOptions.BodyAdmission = bodyAdmission
		trustedHandler, handlerErr := clientpluginin.NewHandler(
			registration.client,
			registration.prefix,
			intakeModule,
			jobModule,
			waiter,
			authenticator,
			a.logger,
			trustedOptions,
		)
		if handlerErr != nil {
			return nil, fmt.Errorf("build trusted Client Protocol %s: %w", registration.prefix, handlerErr)
		}
		manifest := registration.client.Manifest()
		trustedRoutes = append(trustedRoutes, inboundregistry.Plugin{
			ID: manifest.Key.ID, Revision: manifest.Key.Version, Manifest: manifest,
			Routes: []inboundregistry.Route{{Pattern: registration.prefix, Handler: trustedHandler}},
		})
	}
	customHandlers := []http.Handler(nil)
	if customHandler != nil {
		customHandlers = []http.Handler{customHandler}
	}
	var mediaHandler http.Handler
	if verifier, ok := objectStore.(mediain.URLVerifier); ok {
		mediaHandler, err = mediain.NewHandler(objectStore, verifier)
		if err != nil {
			return nil, fmt.Errorf("build Media delivery handler: %w", err)
		}
	}
	clientHandler, err := mountClientProtocolsWithPlatformAndMedia(ingressHandler, unifiedAsyncHandler, sharedImageHandler, geminiImagesHandler, nil, mediaHandler, customHandlers, trustedRoutes)
	if err != nil {
		return nil, err
	}
	exchangeRepository, err := postgresplatform.NewUsageHTTPExchangeRepository(pool)
	if err != nil {
		return nil, fmt.Errorf("build Usage HTTP exchange repository: %w", err)
	}
	// The model catalog is a read-only compatibility endpoint. It is mounted
	// outside the protocol registry at the exact /v1/models path so Gemini's
	// /v1/models/{model}:generateContent route remains unchanged.
	publicHandler := mountPublicModelRoute(clientHandler, newPublicModelsHandler(authenticator, postgresPublicModelLister{pool: pool}, a.logger))
	return clienthttp.CaptureHTTPExchanges(publicHandler, exchangeRepository.Record, a.logger), nil
}

// trustedClientHandlerOptions shares the public API's admission behavior while
// preserving the registration's per-plugin body and response limits.
func trustedClientHandlerOptions(registration trustedClientRoute, admission *clienthttp.Admission) clientpluginin.HandlerOptions {
	options := registration.config
	options.Admission = admission
	return options
}

func (a *Application) buildOperator(ctx context.Context, pool *pgxpool.Pool, providerHealthStore *redisplatform.ProviderHealthStore, projectionStores ...*redisplatform.ProjectionStore) (http.Handler, error) {
	repository, err := postgresplatform.NewOperatorRepository(pool)
	if err != nil {
		return nil, err
	}
	pluginCatalog, err := a.buildPluginCatalog()
	if err != nil {
		return nil, fmt.Errorf("build Operator Plugin Catalog: %w", err)
	}
	var providerCredentialKeyring *providersecrets.Keyring
	if len(a.config.ProviderMasterKey) > 0 {
		providerCredentialKeyring, err = providersecrets.NewSingleKeyring(a.config.ProviderKeyVersion, a.config.ProviderMasterKey)
		if err != nil {
			return nil, fmt.Errorf("build Operator Provider Credential keyring: %w", err)
		}
	}
	providerConfigManager, err := controlplane.NewProviderConfigManager(
		repository,
		idgen.NewULIDGenerator(clock.System{}),
		providerCredentialKeyring,
		a.config.ProviderKeyVersion,
		pluginCatalog,
	)
	if err != nil {
		return nil, fmt.Errorf("build Provider Config Manager: %w", err)
	}
	modelConfigManager, err := controlplane.NewModelConfigManager(
		repository,
		idgen.NewULIDGenerator(clock.System{}),
	)
	if err != nil {
		return nil, fmt.Errorf("build Model Config Manager: %w", err)
	}
	modelActivationManager, err := controlplane.NewModelActivationManager(repository)
	if err != nil {
		return nil, fmt.Errorf("build Model Activation Manager: %w", err)
	}
	discoveryResolver, err := postgresplatform.NewModelDiscoveryResolver(pool, postgresplatform.ProviderResolverConfig{Keyring: providerCredentialKeyring})
	if err != nil {
		return nil, fmt.Errorf("build model discovery resolver: %w", err)
	}
	discoveryClient, err := modeldiscovery.New(modeldiscovery.Config{Egress: a.outboundEgress()})
	if err != nil {
		return nil, fmt.Errorf("build model discovery network policy: %w", err)
	}
	discoveryManager, err := controlplane.NewModelDiscoveryManager(discoveryResolver, discoveryClient)
	if err != nil {
		return nil, fmt.Errorf("build model discovery manager: %w", err)
	}
	routeConfigManager, err := controlplane.NewRouteConfigManager(repository)
	if err != nil {
		return nil, fmt.Errorf("build Route Config Manager: %w", err)
	}
	clientKeyConfigManager, err := controlplane.NewClientKeyConfigManager(
		repository,
		idgen.NewULIDGenerator(clock.System{}),
		a.config.ClientKeyPepper,
	)
	if err != nil {
		return nil, fmt.Errorf("build Client Key Config Manager: %w", err)
	}
	catalog, err := controlplane.NewCatalog(repository)
	if err != nil {
		return nil, err
	}
	channelModels, err := controlplane.NewChannelModelsCatalog(repository)
	if err != nil {
		return nil, err
	}
	modelRouting, err := controlplane.NewModelRoutingCatalog(repository)
	if err != nil {
		return nil, err
	}
	modelDomain := a.config.SchedulerDomain
	if modelDomain == "" {
		modelDomain = defaultSchedulerDomain
	}
	var runtimeReader operatorhttp.ChannelRuntimeReader
	var modelRuntimeReader operatorhttp.ModelRuntimeBatchReader
	if len(projectionStores) > 0 && projectionStores[0] != nil {
		reader := channelRuntimeReader{channels: repository, models: repository, projections: projectionStores[0], domain: modelDomain}
		runtimeReader = reader
		modelRuntimeReader = reader
	}
	channelModelSelection, err := controlplane.NewChannelModelSelectionManager(repository, idgen.NewULIDGenerator(clock.System{}), pluginCatalog, modelDomain)
	if err != nil {
		return nil, err
	}
	clientTemplateStore, err := postgresplatform.NewClientProtocolTemplateControlRepository(pool)
	if err != nil {
		return nil, err
	}
	clientTemplateManager, err := controlplane.NewClientProtocolTemplateManager(clientTemplateStore)
	if err != nil {
		return nil, err
	}
	providerTemplateStore, err := postgresplatform.NewProtocolTemplateControlRepository(pool)
	if err != nil {
		return nil, err
	}
	providerTemplateManager, err := controlplane.NewProtocolTemplateManager(providerTemplateStore)
	if err != nil {
		return nil, err
	}
	protocolPluginStore, err := postgresplatform.NewProtocolPluginRepository(pool)
	if err != nil {
		return nil, err
	}
	protocolPluginManager, err := controlplane.NewProtocolPluginManager(protocolPluginStore)
	if err != nil {
		return nil, err
	}
	protocolPluginManager.WithPluginCatalog(pluginCatalog)
	combinedPluginCatalog := controlplane.NewCatalogWithProtocolPlugins(pluginCatalog, protocolPluginStore)
	pluginReleases, err := controlplane.NewGitHubPluginReleases(a.outboundEgress())
	if err != nil {
		return nil, err
	}
	clientKeyConfigManager.WithPluginCatalog(combinedPluginCatalog)
	updateChecker, err := updatecheck.New(updatecheck.Config{
		CurrentVersion: a.version,
		Egress:         a.outboundEgress(),
	})
	if err != nil {
		return nil, fmt.Errorf("build system update checker: %w", err)
	}
	a.updateManager = selfupdate.New(ctx, selfupdate.Config{
		Directory: os.Getenv("MEDIA2API_SELF_UPDATE_DIR"), CurrentVersion: a.version,
		Enabled: selfupdate.IsSupervised() && a.config.Role == RoleAll,
		Checker: updateChecker, Egress: a.outboundEgress(),
		Restart: func() {
			select {
			case a.restartRequested <- struct{}{}:
			default:
			}
		},
	})
	var systemSettingsManager *controlplane.SystemSettingsManager
	if a.systemSettingsStore != nil {
		systemSettingsManager, err = controlplane.NewSystemSettingsManager(a.systemSettingsStore)
		if err != nil {
			return nil, fmt.Errorf("build System Settings Manager: %w", err)
		}
	}
	candidates, err := postgresplatform.NewRoutingRepository(pool)
	if err != nil {
		return nil, err
	}
	providerCatalog := a.providerCatalog
	if providerCatalog == nil {
		providerCatalog = providerbuiltin.DefaultCatalog()
	}
	routingConfig := routing.DefaultModuleConfig()
	routingConfig.MediaDefaults = a.mediaDefaultsResolver()
	routingModule, err := routing.NewModule(providerCatalog, routingConfig)
	if err != nil {
		return nil, err
	}
	var simulator *controlplane.Simulator
	if providerHealthStore == nil {
		simulator, err = controlplane.NewSimulator(routingModule, candidates)
	} else {
		simulator, err = controlplane.NewHealthAwareSimulator(routingModule, candidates, providerHealthStore)
	}
	if err != nil {
		return nil, err
	}
	var usageImageStore artifactapp.ObjectStore
	var usageImageStoreName string
	usageImageFetcher, err := a.newRemoteImageReader(a.config.ArtifactMaxObjectBytes)
	if err != nil {
		return nil, fmt.Errorf("build Operator usage image fetcher: %w", err)
	}
	usageImageValidator, err := artifactapp.NewImageValidator(artifactapp.ImageValidatorConfig{MaxPixels: 100_000_000, MaxDimension: 16_384})
	if err != nil {
		return nil, err
	}
	if a.systemSettingsStore != nil || a.config.ObjectStoreDriver != "" || a.config.ObjectStoreRoot != "" {
		usageImageStore, usageImageStoreName, err = a.newObjectStore()
		if err != nil {
			return nil, fmt.Errorf("build Operator usage image Object Store: %w", err)
		}
	}
	return operatorhttp.NewHandler(catalog, simulator, a.config.OperatorToken, a.logger, operatorhttp.Options{
		PluginCatalog:           combinedPluginCatalog,
		PluginRuntime:           controlplane.NewPluginRuntimeService(combinedPluginCatalog, postgresplatform.NewPluginRuntimeRepository(pool)),
		ProtocolPluginManager:   protocolPluginManager,
		PluginReleases:          pluginReleases,
		PluginSources:           controlplane.NewPluginSourceManager(protocolPluginStore, pluginReleases).WithPluginCatalog(pluginCatalog),
		MaxConcurrentRequests:   a.config.OperatorMaxInFlight,
		ProviderConfigManager:   providerConfigManager,
		ModelDiscovery:          discoveryManager,
		ChannelModels:           channelModels,
		ModelRouting:            modelRouting,
		ChannelModelSelection:   channelModelSelection,
		ModelManagement:         channelModelSelection,
		ModelConfigManager:      modelConfigManager,
		ModelActivationManager:  modelActivationManager,
		RouteConfigManager:      routeConfigManager,
		ClientKeyConfigManager:  clientKeyConfigManager,
		ClientTemplateManager:   clientTemplateManager,
		ProviderTemplateManager: providerTemplateManager,
		TemplateCatalog:         postgresplatform.NewTemplateCatalogRepository(pool),
		ChannelRuntime:          runtimeReader,
		ModelRuntime:            modelRuntimeReader,
		// Usage logs are a Job-level projection: one row per accepted media
		// request. Attempts, retries, events and artifacts are aggregated by
		// the catalog query and are not exposed as separate log entries.
		UsageLogs:                 catalog,
		UsageArtifacts:            repository,
		UsageArtifactStore:        usageImageStore,
		UsageArtifactStoreName:    usageImageStoreName,
		UsageArtifactMaxBytes:     a.config.ArtifactMaxObjectBytes,
		UsageImageStagingMaxBytes: a.config.OperatorUsageImageStagingMaxBytes,
		UsageExternalImages:       usageImageFetcher,
		UsageImageValidator:       usageImageValidator,
		SystemSettingsManager:     systemSettingsManager,
		StorageProfileTester: operatorhttp.StorageProfileTesterFunc(func(ctx context.Context, profileID string) (bool, error) {
			if systemSettingsManager == nil {
				return false, controlplane.ErrSystemSettingsUnavailable
			}
			settings, err := systemSettingsManager.GetSystemSettings(ctx)
			if err != nil {
				return false, err
			}
			var profile *controlplane.StorageProfileRuntime
			for i := range settings.StorageProfilesRuntime {
				if settings.StorageProfilesRuntime[i].ID == profileID {
					profile = &settings.StorageProfilesRuntime[i]
					break
				}
			}
			if profile == nil {
				return false, nil
			}
			store, err := objectstores3.New(objectstores3.Config{
				Endpoint: profile.Endpoint, PublicEndpoint: profile.PublicEndpoint, Bucket: profile.Bucket,
				AccessKey: profile.AccessKey, SecretKey: profile.SecretKey, Region: profile.Region,
				Secure: profile.Secure, PathStyle: profile.PathStyle, Egress: a.outboundEgress(),
			})
			if err != nil {
				return true, err
			}
			probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			return true, store.TestConnection(probeCtx)
		}),
		SystemUpdateStatusManager: updateChecker,
		SystemUpdateManager:       a.updateManager,
	})
}

func (a *Application) effectiveArtifactURLTTL() time.Duration {
	if a.runtimeSettings != nil && a.runtimeSettings.ArtifactURLTTLSeconds > 0 {
		return time.Duration(a.runtimeSettings.ArtifactURLTTLSeconds) * time.Second
	}
	return a.config.ArtifactURLTTL
}

func (a *Application) effectiveUploadTimeout() time.Duration {
	if a.runtimeSettings != nil && a.runtimeSettings.UploadTimeoutSeconds > 0 {
		return time.Duration(a.runtimeSettings.UploadTimeoutSeconds) * time.Second
	}
	return 30 * time.Second
}

func (a *Application) mediaDefaultsResolver() func(context.Context) (channelpolicy.Media, error) {
	return func(ctx context.Context) (channelpolicy.Media, error) {
		settings := a.runtimeSettings
		if a.systemSettingsStore != nil {
			current, err := a.systemSettingsStore.GetSystemSettings(ctx)
			if err != nil {
				return channelpolicy.Media{}, err
			}
			settings = &current
		}
		defaults := channelpolicy.Media{
			Storage:              controlplane.ResolveStorageMode(controlplane.StorageModeEnvironment, a.config.ObjectStoreDriver),
			UploadTimeoutSeconds: 30, OutputSaveMode: channelpolicy.SaveOnDemand,
			ArtifactURLTTLSeconds: int(a.config.ArtifactURLTTL / time.Second),
			CountMode:             controlplane.ParameterModeNative,
			LocalCountLimit:       controlplane.DefaultLocalCountLimit,
			DefaultCount:          controlplane.DefaultImageCount,
			MaxCount:              controlplane.DefaultMaxImageCount,
			OutputFormatMode:      controlplane.ParameterModeNative,
			ResponseFormatMode:    controlplane.ParameterModeNative,
		}
		if defaults.Storage == controlplane.StorageModeProfile {
			defaults.Storage = "S3"
			defaults.StorageProfileID = "environment"
		}
		if settings != nil {
			defaults.Storage = controlplane.ResolveStorageMode(settings.StorageMode, a.config.ObjectStoreDriver)
			if defaults.Storage == controlplane.StorageModeProfile {
				defaults.Storage = "S3"
				if settings.StorageMode == controlplane.StorageModeEnvironment {
					defaults.StorageProfileID = "environment"
				} else {
					defaults.StorageProfileID = settings.DefaultStorageProfileID
				}
			}
			defaults.Delivery = settings.ResponseDeliveryPolicy
			defaults.OutputFormat = settings.DefaultOutputFormat
			defaults.CountMode = settings.ImageCountMode
			defaults.LocalCountLimit = settings.LocalCountLimit
			defaults.DefaultCount = settings.DefaultImageCount
			defaults.MaxCount = settings.MaxImageCount
			defaults.OutputFormatMode = settings.OutputFormatMode
			defaults.ResponseFormatMode = settings.ResponseFormatMode
			defaults.UploadTimeoutSeconds = settings.UploadTimeoutSeconds
			if !channelpolicy.ValidOutputSaveMode(settings.OutputSaveMode) {
				return channelpolicy.Media{}, fmt.Errorf("invalid persisted output_save_mode")
			}
			defaults.OutputSaveMode = settings.OutputSaveMode
			hours := settings.OutputRetentionHours
			defaults.OutputRetentionHours = &hours
			defaults.ArtifactURLTTLSeconds = settings.ArtifactURLTTLSeconds
		}
		return defaults, defaults.Validate()
	}
}

func (a *Application) signedURLTTLResolver() func(context.Context) (time.Duration, error) {
	if a.systemSettingsStore == nil {
		return nil
	}
	return func(ctx context.Context) (time.Duration, error) {
		settings, err := a.systemSettingsStore.GetSystemSettings(ctx)
		if err != nil {
			return 0, err
		}
		if settings.ArtifactURLTTLSeconds < 1 {
			return 0, fmt.Errorf("persisted Artifact URL TTL is invalid: %d seconds", settings.ArtifactURLTTLSeconds)
		}
		return time.Duration(settings.ArtifactURLTTLSeconds) * time.Second, nil
	}
}

func mountClientProtocols(ingress, unifiedAsync, openAIImages, geminiImages http.Handler, custom ...http.Handler) (http.Handler, error) {
	return mountClientProtocolsWithTrusted(ingress, unifiedAsync, openAIImages, geminiImages, custom, nil)
}

func mountClientProtocolsWithTrusted(ingress, unifiedAsync, openAIImages, geminiImages http.Handler, custom []http.Handler, trusted []inboundregistry.Plugin) (http.Handler, error) {
	return mountClientProtocolsWithPlatform(ingress, unifiedAsync, openAIImages, geminiImages, nil, custom, trusted)
}

func mountClientProtocolsWithPlatform(ingress, unifiedAsync, openAIImages, geminiImages, platformImages http.Handler, custom []http.Handler, trusted []inboundregistry.Plugin) (http.Handler, error) {
	return mountClientProtocolsWithPlatformAndMedia(ingress, unifiedAsync, openAIImages, geminiImages, platformImages, nil, custom, trusted)
}

func mountClientProtocolsWithPlatformAndMedia(ingress, unifiedAsync, openAIImages, geminiImages, _ http.Handler, mediaHandler http.Handler, custom []http.Handler, trusted []inboundregistry.Plugin) (http.Handler, error) {
	if ingress == nil || unifiedAsync == nil || openAIImages == nil || geminiImages == nil {
		return nil, fmt.Errorf("Artifact Ingress, Unified Async, OpenAI Images, and Gemini Images handlers are required")
	}
	if len(custom) > 1 {
		return nil, fmt.Errorf("at most one Custom Client Protocol handler is supported")
	}
	if len(custom) == 1 && custom[0] == nil {
		return nil, fmt.Errorf("Custom Client Protocol handler cannot be nil")
	}
	handlers := map[string]http.Handler{
		"artifact-ingress": ingress, "unified-async": unifiedAsync,
		"openai-images": openAIImages, "gemini-images": geminiImages,
	}
	if len(custom) == 1 {
		handlers["custom"] = custom[0]
	}
	plugins := make([]inboundregistry.Plugin, 0, len(handlers)+len(trusted))
	for _, declaration := range builtinClientProtocolDeclarations() {
		// Media2API Images is documented as a separate protocol, but its
		// runtime route is the same shared /v1/images/* entry mounted by the
		// OpenAI declaration above. Mounting it a second time would make the
		// registry reject the route as a duplicate.
		if declaration.manifest.Key.ID == "platform-images" {
			continue
		}
		if handler := handlers[declaration.manifest.Key.ID]; handler != nil {
			plugins = append(plugins, declaration.bind(handler))
		}
	}
	plugins = append(plugins, trusted...)
	catalog, err := inboundregistry.New(plugins...)
	if err != nil {
		return nil, fmt.Errorf("build Client Protocol route catalog: %w", err)
	}
	clientHandler, err := catalog.Handler()
	if err != nil {
		return nil, err
	}
	if mediaHandler == nil {
		return clientHandler, nil
	}
	// Signed media URLs are mounted beside, rather than inside, the
	// authenticated Client Protocol catalog. They carry their own HMAC
	// capability and must not be blocked by Client Key authentication.
	mux := http.NewServeMux()
	mux.Handle(mediain.Path, mediaHandler)
	mux.Handle("/", clientHandler)
	return mux, nil
}

func ingressContentBodyLimit(maxObjectBytes int64) int64 {
	if maxObjectBytes > math.MaxInt64/2 {
		return math.MaxInt64
	}
	return maxObjectBytes * 2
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
