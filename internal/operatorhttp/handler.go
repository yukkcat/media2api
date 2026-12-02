// Package operatorhttp exposes the isolated Operator control plane with bounded
// catalog reads and explicit configuration commands.
// It deliberately uses a separate credential and admission gate from Client
// Protocol traffic.
package operatorhttp

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/go-chi/chi/v5/middleware"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

const (
	defaultMaxConcurrentRequests     = 32
	defaultUsageImageStagingMaxBytes = int64(256 << 20)
	maxRequestBodyBytes              = int64(1 << 20)
)

type Options struct {
	MaxConcurrentRequests int
	// PluginCatalog combines installed metadata with published custom plugins.
	// Missing configuration returns 503 instead of an invented empty catalog.
	PluginCatalog         controlplane.PluginCatalogReader
	PluginRuntime         controlplane.PluginRuntimeReader
	PluginReleases        controlplane.PluginReleaseReader
	PluginSources         PluginSourceManager
	ProtocolPluginManager ProtocolPluginManager
	// ProviderConfigManager owns the write-side Channel/Credential invariants.
	// It is optional for read-only adapters and required by the production
	// Operator role before ProviderConfig routes are usable.
	ProviderConfigManager ProviderConfigManager
	// ModelDiscovery reads a saved Channel's model catalog without executing a Job.
	ModelDiscovery ModelDiscoveryManager
	// ChannelModels joins current model mappings for one saved Channel.
	ChannelModels         ChannelModelsReader
	ModelRouting          ModelRoutingReader
	ChannelModelSelection ChannelModelSelectionManager
	ModelManagement       ModelManagementManager
	// ModelConfigManager owns Public Model and immutable Model Revision writes.
	// It is optional for read-only unit-test adapters and required by the
	// production Operator role before ModelConfig routes are usable.
	ModelConfigManager ModelConfigManager
	// ModelActivationManager atomically switches current revisions with audit.
	ModelActivationManager ModelActivationManager
	// RouteConfigManager owns Model Revision to upstream Channel bindings.
	// It is optional for read-only unit-test adapters and required by the
	// production Operator role before RouteConfig routes are usable.
	RouteConfigManager RouteConfigManager
	// ClientKeyConfigManager owns one-time caller credential generation and
	// policy persistence and version-checked status changes. It is optional for
	// read-only adapters.
	ClientKeyConfigManager ClientKeyConfigManager
	// ClientTemplateManager is optional for read-only unit-test adapters, but
	// must be supplied by the production Operator role before lifecycle writes
	// are exposed. It is deliberately a separate seam from the read catalog.
	ClientTemplateManager ClientProtocolTemplateManager
	// ProviderTemplateManager is independent from ClientTemplateManager: it
	// manages declarative upstream Protocol Templates, never caller contracts.
	ProviderTemplateManager ProviderProtocolTemplateManager
	TemplateCatalog         controlplane.TemplateCatalogReader
	// ChannelRuntime reads the current channel permit projection. It is
	// optional so an Operator process can remain PostgreSQL-only when Redis is
	// not configured; the runtime endpoint then returns 503.
	ChannelRuntime ChannelRuntimeReader
	// ModelRuntime reads public-model permit counts without loading model
	// routing configuration. It is optional for read-only adapters.
	ModelRuntime ModelRuntimeBatchReader
	// UsageLogs exposes one aggregated row per accepted Job. It is optional for
	// read-only test adapters; production wiring supplies the PostgreSQL Catalog.
	UsageLogs                 controlplane.UsageLogReader
	UsageArtifacts            controlplane.UsageArtifactReader
	UsageArtifactStore        artifact.ObjectStore
	UsageArtifactStoreName    string
	UsageArtifactMaxBytes     int64
	UsageImageStagingMaxBytes int64
	UsageExternalImages       ExternalUsageImageReader
	UsageImageValidator       artifact.Validator
	// SystemSettingsManager owns the singleton process-wide storage and delivery
	// configuration. It is optional for read-only adapters and required by the
	// production Operator role for Settings routes.
	SystemSettingsManager SystemSettingsManager
	// StorageProfileTester performs a bounded write/read/delete bucket probe.
	StorageProfileTester StorageProfileTester
	// SystemUpdateStatusManager reads bounded release metadata without mutating
	// the running application. It is optional for read-only test adapters.
	SystemUpdateStatusManager SystemUpdateStatusManager
	SystemUpdateManager       SystemUpdateManager
}

type Adapter struct {
	catalog                controlplane.CatalogReader
	pluginCatalog          controlplane.PluginCatalogReader
	pluginRuntime          controlplane.PluginRuntimeReader
	pluginReleases         controlplane.PluginReleaseReader
	pluginSources          PluginSourceManager
	protocolPlugins        ProtocolPluginManager
	simulator              controlplane.RouteSimulator
	providerConfig         ProviderConfigManager
	modelDiscovery         ModelDiscoveryManager
	channelModels          ChannelModelsReader
	modelRouting           ModelRoutingReader
	channelModelSelection  ChannelModelSelectionManager
	modelManagement        ModelManagementManager
	modelConfig            ModelConfigManager
	modelActivation        ModelActivationManager
	routeConfig            RouteConfigManager
	clientKeyConfig        ClientKeyConfigManager
	clientTemplates        ClientProtocolTemplateManager
	providerTemplates      ProviderProtocolTemplateManager
	templateCatalog        controlplane.TemplateCatalogReader
	channelRuntime         ChannelRuntimeReader
	modelRuntime           ModelRuntimeBatchReader
	usageLogs              controlplane.UsageLogReader
	usageArtifacts         controlplane.UsageArtifactReader
	usageArtifactStore     artifact.ObjectStore
	usageArtifactStoreName string
	usageArtifactMaxBytes  int64
	usageImageStaging      *usageImageStaging
	usageExternalImages    ExternalUsageImageReader
	usageImageValidator    artifact.Validator
	systemSettings         SystemSettingsManager
	storageProfileTester   StorageProfileTester
	systemUpdateStatus     SystemUpdateStatusManager
	systemUpdate           SystemUpdateManager
	logger                 *slog.Logger
}

type tokenAuthenticator struct {
	expected [sha256.Size]byte
}

// The control-plane interfaces still carry Actor/Reason for compatibility with
// older internal adapters. HTTP mutations always provide these fixed values;
// they are not accepted from clients and are never persisted as audit rows.
const defaultOperatorActor = "operator-console"

type admission struct {
	permits chan struct{}
}

func NewHandler(
	catalog controlplane.CatalogReader,
	simulator controlplane.RouteSimulator,
	token string,
	logger *slog.Logger,
	suppliedOptions ...Options,
) (http.Handler, error) {
	if catalog == nil {
		return nil, errors.New("Control Plane Catalog is required")
	}
	if simulator == nil {
		return nil, errors.New("Control Plane Route Simulator is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	if len(suppliedOptions) > 1 {
		return nil, errors.New("only one Operator HTTP options value is allowed")
	}
	options := Options{MaxConcurrentRequests: defaultMaxConcurrentRequests}
	if len(suppliedOptions) == 1 {
		options = suppliedOptions[0]
		if options.MaxConcurrentRequests == 0 {
			options.MaxConcurrentRequests = defaultMaxConcurrentRequests
		}
	}
	if options.UsageImageStagingMaxBytes == 0 {
		options.UsageImageStagingMaxBytes = defaultUsageImageStagingMaxBytes
	}
	if options.UsageImageStagingMaxBytes < 1 {
		return nil, errors.New("Operator usage image staging maximum bytes must be positive")
	}
	if options.UsageArtifactMaxBytes > options.UsageImageStagingMaxBytes {
		return nil, errors.New("Operator usage image staging maximum bytes must be at least the usage artifact maximum bytes")
	}
	gate, err := newAdmission(options.MaxConcurrentRequests)
	if err != nil {
		return nil, err
	}
	authenticator, err := newTokenAuthenticator(token)
	if err != nil {
		return nil, err
	}
	spec, err := generated.GetSpec()
	if err != nil {
		return nil, fmt.Errorf("load Operator OpenAPI contract: %w", err)
	}
	// Older generated specs may still mark the removed metadata as required.
	// Strip those requirements at runtime so the streamlined contract remains
	// usable when an older binary is deployed beside this handler.
	for _, schemaRef := range spec.Components.Schemas {
		if schemaRef == nil || schemaRef.Value == nil {
			continue
		}
		filtered := schemaRef.Value.Required[:0]
		for _, field := range schemaRef.Value.Required {
			if field != "actor" && field != "reason" {
				filtered = append(filtered, field)
			}
		}
		schemaRef.Value.Required = filtered
	}

	adapter := &Adapter{
		catalog:                catalog,
		pluginCatalog:          options.PluginCatalog,
		pluginRuntime:          options.PluginRuntime,
		pluginReleases:         options.PluginReleases,
		pluginSources:          options.PluginSources,
		protocolPlugins:        options.ProtocolPluginManager,
		simulator:              simulator,
		providerConfig:         options.ProviderConfigManager,
		modelDiscovery:         options.ModelDiscovery,
		channelModels:          options.ChannelModels,
		modelRouting:           options.ModelRouting,
		channelModelSelection:  options.ChannelModelSelection,
		modelManagement:        options.ModelManagement,
		modelConfig:            options.ModelConfigManager,
		modelActivation:        options.ModelActivationManager,
		routeConfig:            options.RouteConfigManager,
		clientKeyConfig:        options.ClientKeyConfigManager,
		clientTemplates:        options.ClientTemplateManager,
		providerTemplates:      options.ProviderTemplateManager,
		templateCatalog:        options.TemplateCatalog,
		channelRuntime:         options.ChannelRuntime,
		modelRuntime:           options.ModelRuntime,
		usageLogs:              options.UsageLogs,
		usageArtifacts:         options.UsageArtifacts,
		usageArtifactStore:     options.UsageArtifactStore,
		usageArtifactStoreName: options.UsageArtifactStoreName,
		usageArtifactMaxBytes:  options.UsageArtifactMaxBytes,
		usageImageStaging:      &usageImageStaging{limit: options.UsageImageStagingMaxBytes},
		usageExternalImages:    options.UsageExternalImages,
		usageImageValidator:    options.UsageImageValidator,
		systemSettings:         options.SystemSettingsManager,
		storageProfileTester:   options.StorageProfileTester,
		systemUpdateStatus:     options.SystemUpdateStatusManager,
		systemUpdate:           options.SystemUpdateManager,
		logger:                 logger,
	}
	strict := generated.NewStrictHandlerWithOptions(adapter, nil, generated.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, err error) {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, request, http.StatusRequestEntityTooLarge, "request_too_large", "Operator request body exceeds 1 MiB")
				return
			}
			writeError(writer, request, http.StatusBadRequest, "invalid_request", "Operator request body is invalid")
		},
		ResponseErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, err error) {
			logger.Error("Operator response failed", "request_id", requestID(request.Context()), "error", err)
			writeError(writer, request, http.StatusInternalServerError, "internal_error", "An unexpected control-plane failure occurred")
		},
	})
	router := generated.HandlerWithOptions(strict, generated.ChiServerOptions{
		ErrorHandlerFunc: func(writer http.ResponseWriter, request *http.Request, _ error) {
			writeError(writer, request, http.StatusBadRequest, "invalid_request", "Operator request parameters are invalid")
		},
	})
	validator := nethttpmiddleware.OapiRequestValidatorWithOptions(spec, &nethttpmiddleware.Options{
		Options:              openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		DoNotValidateServers: true,
		ErrorHandlerWithOpts: func(ctx context.Context, err error, writer http.ResponseWriter, request *http.Request, _ nethttpmiddleware.ErrorHandlerOpts) {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(writer, request.WithContext(ctx), http.StatusRequestEntityTooLarge, "request_too_large", "Operator request body exceeds 1 MiB")
				return
			}
			writeError(writer, request.WithContext(ctx), http.StatusBadRequest, "invalid_request", "Request does not conform to the Operator API contract")
		},
	})

	var handler = router
	handler = validator(handler)
	handler = limitRequestBody(maxRequestBodyBytes)(handler)
	handler = gate.middleware(handler)
	handler = authenticator.middleware(handler)
	handler = noStore(handler)
	handler = exposeRequestID(handler)
	handler = ensureRequestID(handler)
	return handler, nil
}

func newTokenAuthenticator(token string) (*tokenAuthenticator, error) {
	if err := ValidateToken(token); err != nil {
		return nil, err
	}
	return &tokenAuthenticator{expected: sha256.Sum256([]byte(token))}, nil
}

func ValidateToken(token string) error {
	if len(token) < 32 || strings.IndexFunc(token, unicode.IsSpace) >= 0 {
		return errors.New("Operator token must contain at least 32 bytes and no whitespace")
	}
	return nil
}

func (authenticator *tokenAuthenticator) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		token, ok := bearerToken(request)
		actual := sha256.Sum256([]byte(token))
		if !ok || subtle.ConstantTimeCompare(actual[:], authenticator.expected[:]) != 1 {
			writer.Header().Set("WWW-Authenticate", `Bearer realm="media2api-operator"`)
			writeError(writer, request, http.StatusUnauthorized, "invalid_operator_token", "Missing or invalid Operator token")
			return
		}
		next.ServeHTTP(writer, request)
	})
}

func bearerToken(request *http.Request) (string, bool) {
	values := request.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func newAdmission(limit int) (*admission, error) {
	if limit < 1 || limit > 10000 {
		return nil, errors.New("Operator maximum concurrent requests must be between 1 and 10000")
	}
	return &admission{permits: make(chan struct{}, limit)}, nil
}

func (gate *admission) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		select {
		case gate.permits <- struct{}{}:
			defer func() { <-gate.permits }()
			next.ServeHTTP(writer, request)
		default:
			writer.Header().Set("Retry-After", "1")
			writeError(writer, request, http.StatusServiceUnavailable, "operator_capacity_exhausted", "Operator API is temporarily at capacity")
		}
	})
}

func limitRequestBody(limit int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			request.Body = http.MaxBytesReader(writer, request.Body, limit)
			next.ServeHTTP(writer, request)
		})
	}
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(writer, request)
	})
}

func exposeRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("x-request-id", requestID(request.Context()))
		next.ServeHTTP(writer, request)
	})
}

func ensureRequestID(next http.Handler) http.Handler {
	generatedID := middleware.RequestID(next)
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if middleware.GetReqID(request.Context()) != "" {
			next.ServeHTTP(writer, request)
			return
		}
		generatedID.ServeHTTP(writer, request)
	})
}

func requestID(ctx context.Context) string {
	if id := middleware.GetReqID(ctx); id != "" {
		return id
	}
	return "unknown"
}

func apiError(ctx context.Context, code, message string) generated.ErrorResponse {
	response := generated.ErrorResponse{}
	response.Error.Code = code
	response.Error.Message = message
	response.Error.RequestId = requestID(ctx)
	return response
}

func writeError(writer http.ResponseWriter, request *http.Request, status int, code, message string) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(apiError(request.Context(), code, message))
}

var _ generated.StrictServerInterface = (*Adapter)(nil)
