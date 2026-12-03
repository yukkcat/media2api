package app

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/operatorhttp"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	redisplatform "github.com/yukkcat/media2api/internal/platform/redis"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/modeldiscovery"
	providersecrets "github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/routing"
	"github.com/yukkcat/media2api/internal/selfupdate"
	"github.com/yukkcat/media2api/internal/updatecheck"
)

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
