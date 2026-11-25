package pluginbridge

import (
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/sdk/plugin"
)

// TrustedProviderFactory constructs one public Provider for a single exact
// Executor resolution. It is a trusted, in-process callback and may receive
// decrypted credential material; callers must not expose it to untrusted or
// dynamically installed code.
type TrustedProviderFactory func(providerbuiltin.ExecutorConfig) (plugin.Provider, error)

// TrustedProviderRegistration describes one public Provider that is compiled
// into the host and registered at startup. It is deliberately not an
// installer: callers must choose the durable identity and the credential
// authentication policy in code, and the resulting revision is still looked
// up exactly by the Route Snapshot.
type TrustedProviderRegistration struct {
	// Provider is the public SDK implementation to bridge.
	Provider plugin.Provider
	// NewProvider is an optional per-resolution constructor. When supplied,
	// the host calls it for every Executor resolution with the exact
	// Channel/Credential-bound ExecutorConfig. The returned Provider is wrapped
	// in a fresh bridge, so configured providers do not share bridge state
	// across routes or credentials. This callback is a trusted, in-process
	// seam; it is not a dynamic plugin installer or an isolation boundary.
	//
	// Provider remains required even when NewProvider is set. It is the
	// startup prototype used to freeze the manifest identity and capability
	// planner, and it preserves compatibility with the original static path.
	NewProvider TrustedProviderFactory
	// Config controls the host capabilities exposed by the bridge. The
	// ArtifactHostFactory is invoked for each lifecycle operation with the
	// frozen execution identity; MaxOutputBytes bounds each returned stream.
	Config ProviderConfig
	// AdapterRevision is optional. When omitted, the manifest identity is
	// converted to plugin/<id>/<version>, making the route identity explicit
	// and collision-resistant without a second mutable registry.
	AdapterRevision string
	// Authenticate decides whether a decrypted Credential has a usable shape
	// for this Provider. It must be supplied by the trusted host; the bridge
	// never treats a missing credential as valid by default.
	Authenticate providerbuiltin.CredentialAuthenticator
}

// NewTrustedRevision validates one public Provider and turns it into the
// internal exact-revision catalog entry. Public code is intentionally exposed
// only through the already-conservative Provider bridge; no Core handle,
// credential bytes, or catalog mutation is passed to the plugin.
func NewTrustedRevision(registration TrustedProviderRegistration) (providerbuiltin.Revision, error) {
	bridge, err := NewWithConfig(registration.Provider, registration.Config)
	if err != nil {
		return providerbuiltin.Revision{}, err
	}
	// Use the bridge snapshot rather than consulting the mutable delegate a
	// second time. A Provider is allowed to compute Manifest dynamically, but
	// the catalog identity must remain exactly the revision validated by New.
	manifest := bridge.Manifest()
	if manifest.Lifecycle != plugin.LifecyclePublished && manifest.Lifecycle != plugin.LifecycleRetired {
		return providerbuiltin.Revision{}, fmt.Errorf("provider manifest lifecycle %q cannot be registered", manifest.Lifecycle)
	}
	if strings.TrimSpace(manifest.Key.ID) == "" || strings.TrimSpace(manifest.Key.Version) == "" {
		return providerbuiltin.Revision{}, fmt.Errorf("provider manifest identity is incomplete")
	}
	if registration.Authenticate == nil {
		return providerbuiltin.Revision{}, fmt.Errorf("trusted Provider %s requires an authenticator", manifest.Key)
	}
	// Public Provider code is protocol-neutral: it owns the wire mapping behind
	// its own exact adapter identity. Persist it in the CUSTOM channel family so
	// the database does not mistake a code Provider for one of the built-in
	// protocol adapters or for a declarative Protocol Template. The reserved
	// plugin/<id>/<version> adapter identity is the durable link back to this
	// immutable startup catalog entry.
	protocol := "CUSTOM"
	adapterRevision := strings.TrimSpace(registration.AdapterRevision)
	if adapterRevision == "" {
		adapterRevision = providerbuiltin.TrustedAdapterRevisionPrefix + manifest.Key.ID + "/" + manifest.Key.Version
	}
	if err := validatePluginToken("trusted Provider adapter revision", adapterRevision, false); err != nil {
		return providerbuiltin.Revision{}, err
	}
	if protocol == "CUSTOM" && !providerbuiltin.IsTrustedRevision(protocol, adapterRevision, "") {
		return providerbuiltin.Revision{}, fmt.Errorf("trusted CUSTOM Provider %s must use adapter revision with %q prefix", manifest.Key, providerbuiltin.TrustedAdapterRevisionPrefix)
	}
	// Keep the startup bridge as the planner and manifest authority. A
	// configured constructor, when present, is deliberately evaluated only at
	// Executor resolution time: credentials, channel URL, HTTP client, and
	// input resolver are all per-resolution values and must never be captured
	// in the process-wide catalog closure.
	factory := func(config providerbuiltin.ExecutorConfig) (provider.Executor, error) {
		if registration.NewProvider == nil {
			return bridge, nil
		}
		// Headers are mutable maps. Give trusted constructors an isolated copy
		// so a provider cannot mutate a map retained by the resolver or another
		// resolution while still receiving the same credential material.
		configured, err := registration.NewProvider(cloneExecutorConfig(config))
		if err != nil {
			return nil, fmt.Errorf("construct trusted Provider %s: %w", manifest.Key, err)
		}
		configuredBridge, err := NewWithConfig(configured, registration.Config)
		if err != nil {
			return nil, fmt.Errorf("bridge configured trusted Provider %s: %w", manifest.Key, err)
		}
		configuredManifest := configuredBridge.Manifest()
		if err := validateConfiguredManifest(manifest, configuredManifest); err != nil {
			return nil, fmt.Errorf("configured trusted Provider %s: %w", manifest.Key, err)
		}
		return configuredBridge, nil
	}

	return providerbuiltin.Revision{
		Protocol:        protocol,
		AdapterRevision: adapterRevision,
		Implementation:  providerbuiltin.Implementation("PUBLIC_PLUGIN_V1"),
		PluginManifest:  manifest,
		Planner:         provider.CapabilityPlannerFunc(bridge.PlanSubmission),
		Factory:         factory,
		Authenticate:    registration.Authenticate,
	}, nil
}

// cloneExecutorConfig copies the mutable credential header map at the trusted
// constructor seam. Other fields are immutable values or host-owned pointers;
// those pointers intentionally retain their per-resolution identity.
func cloneExecutorConfig(config providerbuiltin.ExecutorConfig) providerbuiltin.ExecutorConfig {
	if config.Headers != nil {
		config.Headers = config.Headers.Clone()
	}
	return config
}

// validateConfiguredManifest keeps a per-resolution Provider on the exact
// revision that was registered at startup. Descriptive fields may be
// configured by an implementation, but kind, identity, SDK API/schema, and
// lifecycle are catalog identity and therefore cannot drift.
func validateConfiguredManifest(expected, actual plugin.Manifest) error {
	if expected.Key != actual.Key {
		return fmt.Errorf("manifest identity drift: got %s, want %s", actual.Key, expected.Key)
	}
	if expected.APIVersion != actual.APIVersion || expected.SchemaVersion != actual.SchemaVersion {
		return fmt.Errorf("manifest API/schema drift: got %q/%q, want %q/%q", actual.APIVersion, actual.SchemaVersion, expected.APIVersion, expected.SchemaVersion)
	}
	if expected.Lifecycle != actual.Lifecycle {
		return fmt.Errorf("manifest lifecycle drift: got %q, want %q", actual.Lifecycle, expected.Lifecycle)
	}
	return nil
}
