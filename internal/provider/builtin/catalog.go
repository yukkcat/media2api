// Package builtin owns the immutable catalog of built-in Provider plugin
// revisions shipped in this process. Each entry contains the protocol Adapter
// implementation plus its optional public Plugin Manifest. Routing and provider
// execution use the same catalog so a frozen revision cannot be planned by one
// implementation and executed by another.
package builtin

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/provider"
	providerfake "github.com/yukkcat/media2api/internal/provider/fake"
	"github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/openai"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	providerasync "github.com/yukkcat/media2api/internal/provider/unifiedasync"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// PluginVersion is the current published release of the OpenAI / M2A OpenAI
// shipped code plugins. Durable adapter revisions remain independent so
// existing route snapshots continue to resolve when release metadata updates.
const PluginVersion = "1.1.0"

// GeminiPluginVersion advances independently because package revisions are
// immutable once persisted by an installation.
const GeminiPluginVersion = "1.1.0"

// UnifiedAsyncPluginVersion includes delivery-aware image artifact queries.
const UnifiedAsyncPluginVersion = "1.0.1"

// Implementation identifies the concrete code Adapter selected after an exact
// catalog lookup. It is process-local and never persisted; Protocol,
// AdapterRevision, and TemplateRevision are the durable identity. A
// PluginManifest, when present, is descriptive metadata for the same entry.
type Implementation string

const (
	ImplementationFake              Implementation = "FAKE_V1"
	ImplementationOpenAIImagesV1    Implementation = "OPENAI_IMAGES_V1"
	ImplementationMedia2APIImagesV1 Implementation = "MEDIA2API_IMAGES_V1"
	ImplementationGeminiGenerateV1  Implementation = "GEMINI_GENERATE_CONTENT_V1"
	ImplementationCustomJSONV1      Implementation = "CUSTOM_JSON_V1"
	ImplementationUnifiedAsyncV1    Implementation = "MEDIA2API_UNIFIED_ASYNC_V1"
)

// ExecutorConfig is the bounded, per-Resolve construction context supplied to
// one Provider Adapter Factory. It contains only the credential material and
// shared runtime capabilities needed to construct an Executor; it does not
// expose PostgreSQL, Valkey, routing, or scheduler internals.
type ExecutorConfig struct {
	Signing          *provider.SigningCredentials
	BaseURL          string
	APIKey           string
	Headers          http.Header
	APIVersion       string
	PollPathTemplate string
	PollMethod       string
	CancelPath       string
	CancelMethod     string
	HTTP             *httpx.Client
	InputResolver    provider.InputResolver
	ProgressSink     provider.ProgressSink
	MaxInputBytes    int64
	MaxOutputBytes   int64
	Egress           *egress.Factory
}

// ExecutorFactory constructs an Executor for one exact Provider Adapter
// revision. Factories are registered in the immutable Catalog at process
// startup; they cannot select another revision or perform route selection.
type ExecutorFactory func(ExecutorConfig) (provider.Executor, error)

// CredentialAuthenticator decides whether decrypted credential material has a
// usable authentication shape for one exact Adapter revision. Keeping this
// rule beside the Factory removes implementation switches from the resolver.
type CredentialAuthenticator func(apiKey string, headers http.Header) bool

// Revision binds one exact durable identity to both its pure Capability
// Planner and its concrete code implementation.
type Revision struct {
	Protocol         string
	AdapterRevision  string
	TemplateRevision string
	Implementation   Implementation
	// PluginManifest describes a built-in Provider plugin for diagnostics and
	// catalog inspection. It is deliberately separate from the durable
	// Protocol/AdapterRevision/TemplateRevision route identity: adding a
	// descriptor must not rewrite existing Route Snapshots.
	PluginManifest publicplugin.Manifest
	Planner        provider.CapabilityPlanner
	Factory        ExecutorFactory
	Authenticate   CredentialAuthenticator
	// Template is set only for a CUSTOM revision. A compiled Template is
	// immutable, so this keeps planning and execution tied to one exact entry.
	Template *providertemplate.Template
}

// CodePluginDescriptor is a credential-free description of one registered
// code Provider. It exposes the exact route identity without an Executor,
// Planner, Factory, or declarative template definition. Capabilities describe
// the plugin implementation; they do not guarantee a configured upstream is
// available or accepts a particular request.
type CodePluginDescriptor struct {
	Manifest        publicplugin.Manifest
	Protocol        string
	AdapterRevision string
	Origin          string
}

// TrustedAdapterRevisionPrefix identifies process-local code Providers that
// are registered by the host rather than backed by a declarative Protocol
// Template. Trusted Providers use the CUSTOM channel family so existing
// routing and attempt schemas remain compatible, but carry an explicit
// adapter identity and an empty template revision.
const TrustedAdapterRevisionPrefix = "plugin/"

// TrustedRevisionSegmentPattern keeps the process-local plugin identity
// injective when it is persisted as plugin/<id>/<version>. Manifest tokens
// are intentionally broader, but a slash (or a wildcard/control character)
// would make the two path segments ambiguous in a durable Route Snapshot.
var trustedRevisionSegmentPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)

// IsTrustedRevision reports whether a durable route identity refers to a
// startup-registered trusted Provider. The predicate is intentionally strict:
// only CUSTOM routes with an empty template revision and the reserved plugin/
// adapter prefix qualify. Declarative CUSTOM templates continue to require a
// published database revision.
func IsTrustedRevision(protocol, adapterRevision, templateRevision string) bool {
	if !strings.EqualFold(strings.TrimSpace(protocol), "CUSTOM") ||
		strings.TrimSpace(templateRevision) != "" {
		return false
	}
	// Keep the durable identity strict. Callers may normalize protocol casing,
	// but an adapter revision containing surrounding whitespace is not the same
	// exact revision that was registered in the process catalog.
	if adapterRevision != strings.TrimSpace(adapterRevision) ||
		!strings.HasPrefix(adapterRevision, TrustedAdapterRevisionPrefix) {
		return false
	}
	suffix := strings.TrimPrefix(adapterRevision, TrustedAdapterRevisionPrefix)
	parts := strings.Split(suffix, "/")
	return len(parts) == 2 && trustedRevisionSegmentPattern.MatchString(parts[0]) && trustedRevisionSegmentPattern.MatchString(parts[1])
}

type revisionKey struct {
	protocol         string
	adapterRevision  string
	templateRevision string
}

// Catalog is immutable after construction and safe for concurrent reads.
type Catalog struct {
	entries  map[revisionKey]Revision
	planners *provider.CapabilityPlannerRegistry
}

// RevisionCatalog resolves both halves of one exact Provider Protocol
// identity. Routing uses its Capability Planner while Provider Resolution uses
// its concrete Revision, so callers must share one instance rather than keep
// independently refreshed catalogs.
type RevisionCatalog interface {
	Resolve(provider.ExecutionSnapshot) (Revision, bool)
	provider.CapabilityPlannerResolver
}

var defaultCatalog = mustNewCatalog(builtInRevisions()...)

func builtInRevisions() []Revision {
	return []Revision{
		{
			Protocol:        "FAKE",
			AdapterRevision: providerfake.AdapterRevision,
			Implementation:  ImplementationFake,
			PluginManifest:  builtInProviderManifest("fake-images", providerfake.AdapterRevision, "Fake Images Provider", "Deterministic image provider used by tests", "image.generate", "poll", publicplugin.CapabilityArtifactOutput),
			Planner:         provider.CapabilityPlannerFunc(providerfake.PlanSubmission),
			Factory:         fakeExecutorFactory,
			Authenticate:    fakeAuthenticator,
		},
		{
			Protocol:        "OPENAI",
			AdapterRevision: openai.AdapterRevision,
			Implementation:  ImplementationOpenAIImagesV1,
			PluginManifest:  withProtocolFamily(withDocumentation(builtInProviderManifest("openai-images", PluginVersion, "OpenAI Images Provider", "OpenAI Images provider protocol", "image.generate", "image.edit", "image.variation", "image.stream", "poll", publicplugin.CapabilityArtifactInput, publicplugin.CapabilityArtifactOutput), openai.ProtocolDocumentation(false)), "media2api/openai-images", "OpenAI Images", publicplugin.ProtocolFamilyOfficial),
			Planner:         provider.CapabilityPlannerFunc(openai.PlanSubmission),
			Factory:         openAIExecutorFactory,
			Authenticate:    openAIAuthenticator,
		},
		{
			Protocol:        "MEDIA2API",
			AdapterRevision: openai.Media2APIAdapterRevision,
			Implementation:  ImplementationMedia2APIImagesV1,
			PluginManifest:  withProtocolFamily(withDocumentation(builtInProviderManifest("media2api-images", PluginVersion, "M2A OpenAI Images", "GPT Image compatible platform image protocol", "image.generate", "image.edit", "poll", publicplugin.CapabilityArtifactInput, publicplugin.CapabilityArtifactOutput), openai.Media2APIProviderDocumentation()), "media2api/platform-images", "M2A OpenAI Images", publicplugin.ProtocolFamilyPlatform),
			Planner:         provider.CapabilityPlannerFunc(openai.PlanMedia2APISubmission),
			Factory:         media2APIExecutorFactory,
			Authenticate:    openAIAuthenticator,
		},
		{
			Protocol:        "MEDIA2API",
			AdapterRevision: providerasync.AdapterRevision,
			Implementation:  ImplementationUnifiedAsyncV1,
			PluginManifest:  withProtocolFamily(withDocumentation(builtInProviderManifest("unified-async", UnifiedAsyncPluginVersion, "M2A Async Jobs Provider", "将平台中间态请求转换为渠道上游的 M2A Async Jobs 接口，并跟踪任务状态与结果", "image.generate", "image.edit", "image.variation", "image.upscale", "video.generate", "job.async", "poll", "cancel", publicplugin.CapabilityArtifactInput, publicplugin.CapabilityArtifactOutput), providerasync.ProviderDocumentation()), "media2api/unified-async", "M2A Async Jobs", publicplugin.ProtocolFamilyPlatform),
			Planner:         provider.CapabilityPlannerFunc(providerasync.PlanSubmission),
			Factory:         unifiedAsyncExecutorFactory,
			Authenticate:    openAIAuthenticator,
		},
		{
			Protocol:        "GEMINI",
			AdapterRevision: gemini.AdapterRevision,
			Implementation:  ImplementationGeminiGenerateV1,
			PluginManifest:  withProtocolFamily(withDocumentation(builtInProviderManifest("gemini-images", GeminiPluginVersion, "Gemini Images Provider", "Gemini generateContent image provider protocol", "image.generate", "image.edit", "image.stream", "poll", publicplugin.CapabilityArtifactInput, publicplugin.CapabilityArtifactOutput), gemini.ProtocolDocumentation(false)), "media2api/gemini-images", "Gemini Images", publicplugin.ProtocolFamilyOfficial),
			Planner:         provider.CapabilityPlannerFunc(gemini.PlanSubmission),
			Factory:         geminiExecutorFactory,
			Authenticate:    geminiAuthenticator,
		},
		jsonImageRevision("qwen-images"),
		jsonImageRevision("qwen-native-images"),
		jsonImageRevision("seedream-images"),
		jsonImageRevision("grok-images"),
		jsonImageRevision("wan-images"),
		jsonImageRevision("imagen-images"),
		jsonImageRevision("ideogram-v4-images"),
		jsonImageRevision("jimeng-images"),
		jsonImageRevision("flux-images"),
		jsonImageRevision("stability-images"),
		jsonImageRevision("hunyuan-images"),
		jsonImageRevision("zhipu-images"),
		jsonImageRevision("minimax-images"),
		jsonImageRevision("recraft-images"),
		jsonImageRevision("firefly-images"),
	}
}

func builtInProviderManifest(id, version, name, description string, capabilities ...string) publicplugin.Manifest {
	return publicplugin.Manifest{
		Key:           publicplugin.PluginKey{Kind: publicplugin.PluginKindProvider, ID: id, Version: version},
		APIVersion:    publicplugin.APIVersionV1,
		SchemaVersion: publicplugin.SchemaVersionV1,
		Name:          name,
		Description:   description,
		Capabilities:  append([]string(nil), capabilities...),
		Lifecycle:     publicplugin.LifecyclePublished,
	}
}

func withDocumentation(manifest publicplugin.Manifest, documentation *publicplugin.Documentation) publicplugin.Manifest {
	manifest.Documentation = documentation
	return manifest
}

func withProtocolFamily(manifest publicplugin.Manifest, id, name string, category publicplugin.ProtocolFamilyCategory) publicplugin.Manifest {
	manifest.ProtocolFamily = &publicplugin.ProtocolFamily{ID: id, Name: name, Category: category, Author: "Media2API"}
	return manifest
}

func mustNewCatalog(revisions ...Revision) *Catalog {
	catalog, err := newCatalog(revisions...)
	if err != nil {
		panic(err)
	}
	return catalog
}

// NewCatalog builds an immutable exact-revision catalog. It is useful for
// startup code and tests that need to deploy custom template revisions beside
// the built-in adapters.
func NewCatalog(revisions ...Revision) (*Catalog, error) {
	return newCatalog(revisions...)
}

// NewCatalogWithTrustedRevisions creates the normal built-in catalog and adds
// exact process-local revisions supplied by the host. The caller is expected
// to validate and construct these revisions at startup; this function does
// not make them dynamically installable or mutable.
func NewCatalogWithTrustedRevisions(revisions ...Revision) (*Catalog, error) {
	all := builtInRevisions()
	all = append(all, revisions...)
	return newCatalog(all...)
}

// WithTrustedRevisions returns an immutable Catalog that preserves every
// revision in the current snapshot and adds the supplied process-local
// revisions. It is used when a database-backed template snapshot is refreshed:
// templates may change, but startup-registered trusted Providers must remain
// available to both routing and execution.
func (catalog *Catalog) WithTrustedRevisions(revisions ...Revision) (*Catalog, error) {
	if catalog == nil || catalog.entries == nil {
		return nil, fmt.Errorf("Provider catalog is nil")
	}
	if len(revisions) == 0 {
		return catalog, nil
	}
	all := make([]Revision, 0, len(catalog.entries)+len(revisions))
	for _, revision := range catalog.entries {
		all = append(all, revision)
	}
	all = append(all, revisions...)
	return newCatalog(all...)
}

// NewCatalogWithCustomTemplates creates the normal built-in catalog plus the
// supplied compiled custom Provider Protocol Templates. Each template is
// registered by its immutable revision and duplicate identities are rejected.
func NewCatalogWithCustomTemplates(templates ...*providertemplate.Template) (*Catalog, error) {
	revisions := builtInRevisions()
	for index, compiled := range templates {
		if compiled == nil {
			return nil, fmt.Errorf("custom Protocol Template %d is nil", index)
		}
		revisions = append(revisions, Revision{
			Protocol:         "CUSTOM",
			AdapterRevision:  providertemplate.AdapterRevision,
			TemplateRevision: compiled.Revision(),
			Implementation:   ImplementationCustomJSONV1,
			Planner:          compiled,
			Factory:          customExecutorFactory(compiled),
			Authenticate:     customAuthenticator,
			Template:         compiled,
		})
	}
	return newCatalog(revisions...)
}

func newCatalog(revisions ...Revision) (*Catalog, error) {
	registrations := make([]provider.CapabilityPlannerRegistration, 0, len(revisions))
	entries := make(map[revisionKey]Revision, len(revisions))
	manifestIdentities := make(map[string]struct{}, len(revisions))
	for index, revision := range revisions {
		revision.Protocol = strings.ToUpper(strings.TrimSpace(revision.Protocol))
		revision.AdapterRevision = strings.TrimSpace(revision.AdapterRevision)
		revision.TemplateRevision = strings.TrimSpace(revision.TemplateRevision)
		revision.Implementation = Implementation(strings.TrimSpace(string(revision.Implementation)))
		if err := validatePluginManifest(revision.PluginManifest); err != nil {
			return nil, fmt.Errorf("Provider Adapter revision %d manifest: %w", index, err)
		}
		// Keep the process-local catalog immutable even when a caller reuses or
		// mutates the manifest slice supplied to NewCatalog after construction.
		revision.PluginManifest = publicplugin.CloneManifest(revision.PluginManifest)
		if !isZeroPluginManifest(revision.PluginManifest) {
			identity := revision.PluginManifest.Key.String()
			if _, exists := manifestIdentities[identity]; exists {
				return nil, fmt.Errorf("duplicate built-in Provider plugin manifest %s", identity)
			}
			manifestIdentities[identity] = struct{}{}
		}
		if !revision.Implementation.valid() {
			return nil, fmt.Errorf("built-in Provider Adapter revision %d has invalid implementation %q", index, revision.Implementation)
		}
		if revision.AdapterRevision == "" {
			return nil, fmt.Errorf("Provider Adapter revision %d has no adapter revision", index)
		}
		if revision.Planner == nil {
			return nil, fmt.Errorf("Provider Adapter revision %d has no capability planner", index)
		}
		if revision.Factory == nil {
			return nil, fmt.Errorf("Provider Adapter revision %d has no Executor Factory", index)
		}
		if revision.Factory != nil && revision.Authenticate == nil {
			return nil, fmt.Errorf("Provider Adapter revision %d has no credential authenticator", index)
		}
		if err := validateRevisionImplementation(revision); err != nil {
			return nil, fmt.Errorf("Provider Adapter revision %d: %w", index, err)
		}
		registrations = append(registrations, provider.CapabilityPlannerRegistration{
			Protocol:         revision.Protocol,
			AdapterRevision:  revision.AdapterRevision,
			TemplateRevision: revision.TemplateRevision,
			Planner:          revision.Planner,
		})
		key := catalogKey(revision.Protocol, revision.AdapterRevision, revision.TemplateRevision)
		if _, exists := entries[key]; exists {
			return nil, fmt.Errorf("duplicate built-in Provider Adapter revision %s/%s/%s", key.protocol, key.adapterRevision, key.templateRevision)
		}
		revision.Protocol = key.protocol
		revision.AdapterRevision = key.adapterRevision
		revision.TemplateRevision = key.templateRevision
		entries[key] = revision
	}
	planners, err := provider.NewCapabilityPlannerRegistry(registrations...)
	if err != nil {
		return nil, fmt.Errorf("build built-in Capability Planner registry: %w", err)
	}
	return &Catalog{entries: entries, planners: planners}, nil
}

// Manifests returns immutable descriptors for code-backed Provider plugins in
// this catalog. Declarative templates and legacy test extensions may have no
// descriptor and are omitted. The result is sorted by exact plugin identity so
// startup diagnostics are deterministic.
func (catalog *Catalog) Manifests() []publicplugin.Manifest {
	if catalog == nil || len(catalog.entries) == 0 {
		return nil
	}
	manifests := make([]publicplugin.Manifest, 0, len(catalog.entries))
	for _, revision := range catalog.entries {
		if isZeroPluginManifest(revision.PluginManifest) {
			continue
		}
		manifest := revision.PluginManifest
		manifest = publicplugin.CloneManifest(manifest)
		manifests = append(manifests, manifest)
	}
	sort.Slice(manifests, func(i, j int) bool {
		return manifests[i].Key.String() < manifests[j].Key.String()
	})
	return manifests
}

// CodePluginDescriptors returns a copied, deterministic snapshot of registered
// code Providers for operator inspection. Test Providers, declarative template
// revisions, and descriptor-free legacy extensions are excluded. This only
// reads registration metadata and never constructs or invokes a Provider.
func (catalog *Catalog) CodePluginDescriptors() []CodePluginDescriptor {
	if catalog == nil || len(catalog.entries) == 0 {
		return nil
	}
	descriptors := make([]CodePluginDescriptor, 0, len(catalog.entries))
	for _, revision := range catalog.entries {
		if revision.Implementation == ImplementationFake || revision.Template != nil ||
			revision.TemplateRevision != "" || isZeroPluginManifest(revision.PluginManifest) {
			continue
		}
		manifest := revision.PluginManifest
		manifest = publicplugin.CloneManifest(manifest)
		origin := "builtin"
		if IsTrustedRevision(revision.Protocol, revision.AdapterRevision, revision.TemplateRevision) {
			origin = "trusted"
		}
		descriptors = append(descriptors, CodePluginDescriptor{
			Manifest: manifest, Protocol: revision.Protocol,
			AdapterRevision: revision.AdapterRevision, Origin: origin,
		})
	}
	sort.Slice(descriptors, func(i, j int) bool {
		return descriptors[i].Manifest.Key.String() < descriptors[j].Manifest.Key.String()
	})
	return descriptors
}

// LookupManifest resolves one exact built-in Provider plugin descriptor.
func (catalog *Catalog) LookupManifest(key publicplugin.PluginKey) (publicplugin.Manifest, bool) {
	if catalog == nil {
		return publicplugin.Manifest{}, false
	}
	for _, manifest := range catalog.Manifests() {
		if manifest.Key.Equal(key) {
			return manifest, true
		}
	}
	return publicplugin.Manifest{}, false
}

func validatePluginManifest(manifest publicplugin.Manifest) error {
	if isZeroPluginManifest(manifest) {
		return nil
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	if manifest.Key.Kind != publicplugin.PluginKindProvider {
		return fmt.Errorf("manifest kind must be %q", publicplugin.PluginKindProvider)
	}
	if manifest.Lifecycle != publicplugin.LifecyclePublished && manifest.Lifecycle != publicplugin.LifecycleRetired {
		return fmt.Errorf("manifest lifecycle must be published or retired")
	}
	return nil
}

func isZeroPluginManifest(manifest publicplugin.Manifest) bool {
	return manifest.Key == (publicplugin.PluginKey{}) &&
		manifest.APIVersion == "" &&
		manifest.SchemaVersion == "" &&
		manifest.Name == "" &&
		manifest.Description == "" &&
		len(manifest.Capabilities) == 0 &&
		manifest.Documentation == nil &&
		manifest.ProtocolFamily == nil &&
		manifest.Lifecycle == ""
}

func validateRevisionImplementation(revision Revision) error {
	switch revision.Implementation {
	case ImplementationFake:
		if revision.Protocol != "FAKE" || revision.TemplateRevision != "" || revision.Template != nil {
			return fmt.Errorf("FAKE revisions require protocol FAKE and no template revision")
		}
	case ImplementationOpenAIImagesV1:
		if revision.Protocol != "OPENAI" || revision.TemplateRevision != "" || revision.Template != nil {
			return fmt.Errorf("OpenAI revisions require protocol OPENAI and no template revision")
		}
	case ImplementationGeminiGenerateV1:
		if revision.Protocol != "GEMINI" || revision.TemplateRevision != "" || revision.Template != nil {
			return fmt.Errorf("Gemini revisions require protocol GEMINI and no template revision")
		}
	case ImplementationMedia2APIImagesV1:
		if revision.Protocol != "MEDIA2API" || revision.AdapterRevision != openai.Media2APIAdapterRevision || revision.TemplateRevision != "" || revision.Template != nil {
			return fmt.Errorf("Media2API Images revisions require their exact protocol and adapter revision and no template revision")
		}
	case ImplementationUnifiedAsyncV1:
		if revision.Protocol != "MEDIA2API" || revision.AdapterRevision != providerasync.AdapterRevision || revision.TemplateRevision != "" || revision.Template != nil {
			return fmt.Errorf("Unified Async revisions require their exact protocol and adapter revision and no template revision")
		}
	case ImplementationCustomJSONV1:
		if revision.Protocol != "CUSTOM" {
			return fmt.Errorf("custom JSON revisions require protocol CUSTOM")
		}
		if revision.AdapterRevision != providertemplate.AdapterRevision {
			return fmt.Errorf("custom JSON revisions require adapter revision %q", providertemplate.AdapterRevision)
		}
		if revision.Template == nil {
			return fmt.Errorf("custom JSON revisions require a compiled template")
		}
		if revision.TemplateRevision == "" || revision.Template.Revision() != revision.TemplateRevision {
			return fmt.Errorf("custom JSON template revision does not match the catalog identity")
		}
		compiledPlanner, ok := revision.Planner.(*providertemplate.Template)
		if !ok || compiledPlanner != revision.Template {
			return fmt.Errorf("custom JSON planner must be the catalog template")
		}
	default:
		// Unknown implementation IDs are allowed only when the caller supplies
		// an explicit Factory and credential authenticator. This is the startup
		// registration seam for future trusted code plugins; the durable route
		// identity remains the exact Protocol/Adapter/Template key.
		if revision.Factory == nil || revision.Authenticate == nil {
			return fmt.Errorf("implementation %q requires an Executor Factory and credential authenticator", revision.Implementation)
		}
	}
	return nil
}

// DefaultCatalog returns the process-wide immutable built-in revision catalog.
func DefaultCatalog() *Catalog {
	return defaultCatalog
}

// Resolve returns the exact code-backed revision frozen in an Attempt. It has
// no protocol, Adapter, or template fallback.
func (catalog *Catalog) Resolve(snapshot provider.ExecutionSnapshot) (Revision, bool) {
	if catalog == nil || catalog.entries == nil {
		return Revision{}, false
	}
	revision, ok := catalog.entries[catalogKey(snapshot.Protocol, snapshot.AdapterRevision, snapshot.TemplateRevision)]
	revision.PluginManifest = publicplugin.CloneManifest(revision.PluginManifest)
	return revision, ok
}

// ResolveCapabilityPlanner lets the catalog satisfy the Routing Module's pure
// planner seam without exposing concrete Adapter construction.
func (catalog *Catalog) ResolveCapabilityPlanner(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
	if catalog == nil || catalog.planners == nil {
		return nil, false
	}
	return catalog.planners.ResolveCapabilityPlanner(snapshot)
}

// NewExecutor invokes the exact Factory selected by Resolve. Keeping the nil
// and error semantics here gives callers one small seam and makes accidental
// fallback to another Adapter revision impossible.
func (revision Revision) NewExecutor(config ExecutorConfig) (provider.Executor, error) {
	if revision.Factory == nil {
		return nil, fmt.Errorf("Provider Adapter revision %q has no Executor Factory", revision.AdapterRevision)
	}
	return revision.Factory(config)
}

func fakeExecutorFactory(ExecutorConfig) (provider.Executor, error) {
	return &providerfake.Executor{}, nil
}

func openAIExecutorFactory(config ExecutorConfig) (provider.Executor, error) {
	return openai.New(openAIConfig(config))
}

func media2APIExecutorFactory(config ExecutorConfig) (provider.Executor, error) {
	return openai.NewMedia2API(openAIConfig(config))
}

func unifiedAsyncExecutorFactory(config ExecutorConfig) (provider.Executor, error) {
	return providerasync.New(providerasync.Config{
		BaseURL:        config.BaseURL,
		APIKey:         config.APIKey,
		Headers:        config.Headers,
		HTTP:           config.HTTP,
		InputResolver:  config.InputResolver,
		MaxInputBytes:  config.MaxInputBytes,
		MaxOutputBytes: config.MaxOutputBytes,
	})
}

func openAIConfig(config ExecutorConfig) openai.Config {
	return openai.Config{
		ProgressSink:     config.ProgressSink,
		BaseURL:          config.BaseURL,
		APIKey:           config.APIKey,
		Headers:          config.Headers,
		HTTP:             config.HTTP,
		InputResolver:    config.InputResolver,
		MaxInputBytes:    config.MaxInputBytes,
		MaxOutputBytes:   config.MaxOutputBytes,
		PollPathTemplate: config.PollPathTemplate,
		PollMethod:       config.PollMethod,
		CancelPath:       config.CancelPath,
		CancelMethod:     config.CancelMethod,
	}
}

func geminiExecutorFactory(config ExecutorConfig) (provider.Executor, error) {
	return gemini.New(gemini.Config{
		ProgressSink:     config.ProgressSink,
		BaseURL:          config.BaseURL,
		APIVersion:       config.APIVersion,
		APIKey:           config.APIKey,
		Headers:          config.Headers,
		HTTP:             config.HTTP,
		InputResolver:    config.InputResolver,
		MaxInputBytes:    config.MaxInputBytes,
		MaxOutputBytes:   config.MaxOutputBytes,
		PollPathTemplate: config.PollPathTemplate,
		PollMethod:       config.PollMethod,
		CancelPath:       config.CancelPath,
		CancelMethod:     config.CancelMethod,
	})
}

func customExecutorFactory(template *providertemplate.Template) ExecutorFactory {
	return func(config ExecutorConfig) (provider.Executor, error) {
		return providertemplate.New(providertemplate.Config{
			Template:       template,
			BaseURL:        config.BaseURL,
			APIKey:         config.APIKey,
			Headers:        config.Headers,
			HTTP:           config.HTTP,
			InputResolver:  config.InputResolver,
			MaxInputBytes:  config.MaxInputBytes,
			MaxOutputBytes: config.MaxOutputBytes,
		})
	}
}

func openAIAuthenticator(apiKey string, headers http.Header) bool {
	return strings.TrimSpace(apiKey) != "" || headers.Get("Authorization") != ""
}

func geminiAuthenticator(apiKey string, headers http.Header) bool {
	return strings.TrimSpace(apiKey) != "" || headers.Get("x-goog-api-key") != "" || headers.Get("Authorization") != ""
}

func customAuthenticator(apiKey string, headers http.Header) bool {
	return strings.TrimSpace(apiKey) != "" || len(headers) > 0
}

func fakeAuthenticator(string, http.Header) bool { return true }

func catalogKey(protocol, adapterRevision, templateRevision string) revisionKey {
	return revisionKey{
		protocol:         strings.ToUpper(strings.TrimSpace(protocol)),
		adapterRevision:  strings.TrimSpace(adapterRevision),
		templateRevision: strings.TrimSpace(templateRevision),
	}
}

func (implementation Implementation) valid() bool {
	value := strings.TrimSpace(string(implementation))
	if value == "" || len(value) > 128 {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') &&
			(character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') &&
			character != '_' && character != '-' && character != '.' && character != '/' {
			return false
		}
	}
	return true
}

var _ RevisionCatalog = (*Catalog)(nil)
