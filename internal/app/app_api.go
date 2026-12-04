package app

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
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
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
)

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
		Timeout:                 a.effectiveSyncWaitTimeout(context.Background()),
		TimeoutResolver:         a.effectiveSyncWaitTimeout,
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
	// /v1/images/* entry point. The router selects the adapter from the
	// configured default protocol and Client Key policy; no /v1/platform URL is exposed.
	sharedImageHandler, err := newImageProtocolRouterWithDefault(openAIImagesHandler, platformImagesHandler, authenticator, a.logger, a.effectiveImagesEndpointProtocol)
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

func (a *Application) effectiveArtifactURLTTL() time.Duration {
	if a.runtimeSettings != nil && a.runtimeSettings.ArtifactURLTTLSeconds > 0 {
		return time.Duration(a.runtimeSettings.ArtifactURLTTLSeconds) * time.Second
	}
	return a.config.ArtifactURLTTL
}

func (a *Application) currentSystemSettings(ctx context.Context) *controlplane.SystemSettingsRuntime {
	if a.systemSettingsStore != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if current, err := a.systemSettingsStore.GetSystemSettings(ctx); err == nil {
			return &current
		}
	}
	return a.runtimeSettings
}

func (a *Application) effectiveUploadTimeout() time.Duration {
	if settings := a.currentSystemSettings(context.Background()); settings != nil && settings.UploadTimeoutSeconds > 0 {
		return time.Duration(settings.UploadTimeoutSeconds) * time.Second
	}
	return 30 * time.Second
}

func (a *Application) effectiveUpstreamTimeout(ctx context.Context) time.Duration {
	if settings := a.currentSystemSettings(ctx); settings != nil && settings.UpstreamTimeoutSeconds > 0 {
		return time.Duration(settings.UpstreamTimeoutSeconds) * time.Second
	}
	return a.config.ProviderHTTPTimeout
}

func (a *Application) effectiveWorkerActionTimeout(ctx context.Context) time.Duration {
	upstream := a.effectiveUpstreamTimeout(ctx)
	if upstream > 0 {
		return max(upstream+30*time.Second, a.config.WorkerActionTimeout)
	}
	return a.config.WorkerActionTimeout
}

func (a *Application) effectiveInputDownloadTimeout(ctx context.Context) time.Duration {
	if settings := a.currentSystemSettings(ctx); settings != nil && settings.InputDownloadTimeoutSeconds > 0 {
		return time.Duration(settings.InputDownloadTimeoutSeconds) * time.Second
	}
	return a.config.InputPreparationTimeout
}

func (a *Application) effectiveSyncWaitTimeout(ctx context.Context) time.Duration {
	if settings := a.currentSystemSettings(ctx); settings != nil && settings.SyncWaitTimeoutSeconds > 0 {
		return time.Duration(settings.SyncWaitTimeoutSeconds) * time.Second
	}
	return a.config.NativeSyncWaitTimeout
}

func (a *Application) effectiveImagesEndpointProtocol(ctx context.Context) string {
	if settings := a.currentSystemSettings(ctx); settings != nil && settings.ImagesEndpointProtocol == controlplane.ImagesProtocolOpenAI {
		return controlplane.ImagesProtocolOpenAI
	}
	return controlplane.ImagesProtocolMedia2API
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
			defaults.LocalCountOverflowMode = settings.LocalCountOverflowMode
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
