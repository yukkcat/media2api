package app

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/inputprep"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	redisplatform "github.com/yukkcat/media2api/internal/platform/redis"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providerhttp "github.com/yukkcat/media2api/internal/provider/httpx"
	providersecrets "github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/providerhealth"
	"github.com/yukkcat/media2api/internal/scheduling"
	"github.com/yukkcat/media2api/internal/worker"
)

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
	maxPreparationElapsed := func(callCtx context.Context) time.Duration {
		base := a.effectiveInputDownloadTimeout(callCtx)
		if base > 0 {
			return max(base*2, 2*time.Minute)
		}
		return 4 * time.Minute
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
			MaxElapsed:         maxPreparationElapsed(nil),
			MaxElapsedResolver: maxPreparationElapsed,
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
		Timeout:          a.effectiveUpstreamTimeout(context.Background()),
		TimeoutResolver:  a.effectiveUpstreamTimeout,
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
		Domain:                          a.config.SchedulerDomain,
		ReservePolicy:                   scheduling.ReservationPolicy{LeaseDuration: a.config.WorkerActionLease, MaximumStaleItems: 32, MaximumExpiredLeases: 32, MaximumDelayedPromotes: 64, MaximumHighPriorityRun: 4},
		ReservePollInterval:             a.config.WorkerReservePollInterval,
		LeaseRenewInterval:              a.config.WorkerLeaseRenewInterval,
		ActionTimeout:                   a.effectiveWorkerActionTimeout(context.Background()),
		ActionTimeoutResolver:           a.effectiveWorkerActionTimeout,
		InputPreparationTimeout:         a.effectiveInputDownloadTimeout(context.Background()),
		InputPreparationTimeoutResolver: a.effectiveInputDownloadTimeout,
		RetryDelay:                      a.config.WorkerRetryDelay,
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
