package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/intake"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// ProtocolPlugin is one operator-owned protocol version. Its two definitions
// share a lifecycle; the immutable runtime catalogs remain implementation details.
type ProtocolPlugin struct {
	ID                    string                      `json:"id"`
	Name                  string                      `json:"name"`
	Author                string                      `json:"author"`
	Version               string                      `json:"version"`
	Description           string                      `json:"description"`
	Documentation         *publicplugin.Documentation `json:"documentation,omitempty"`
	ClientDocumentation   *publicplugin.Documentation `json:"client_documentation,omitempty"`
	ProviderDocumentation *publicplugin.Documentation `json:"provider_documentation,omitempty"`
	ExecutorAvailable     *bool                       `json:"executor_available,omitempty"`
	RuntimeRevision       string                      `json:"runtime_revision"`
	Status                string                      `json:"status"`
	DraftVersion          int64                       `json:"draft_version"`
	ClientDefinition      json.RawMessage             `json:"client_definition"`
	ProviderDefinition    json.RawMessage             `json:"provider_definition"`
	CreatedAt             time.Time                   `json:"created_at"`
	UpdatedAt             time.Time                   `json:"updated_at"`
	PublishedAt           *time.Time                  `json:"published_at,omitempty"`
	RetiredAt             *time.Time                  `json:"retired_at,omitempty"`
}

type ProtocolPluginInput struct {
	ID                    string                      `json:"id"`
	Name                  string                      `json:"name"`
	Author                string                      `json:"author"`
	Version               string                      `json:"version"`
	Description           string                      `json:"description"`
	Documentation         *publicplugin.Documentation `json:"documentation,omitempty"`
	ClientDocumentation   *publicplugin.Documentation `json:"client_documentation,omitempty"`
	ProviderDocumentation *publicplugin.Documentation `json:"provider_documentation,omitempty"`
	ClientDefinition      json.RawMessage             `json:"client_definition"`
	ProviderDefinition    json.RawMessage             `json:"provider_definition"`
}

type ProtocolPluginValidation struct {
	CodeBacked      bool
	Input           ProtocolPluginInput
	RuntimeRevision string
	Client          ClientProtocolTemplateValidation
	Provider        ProtocolTemplateValidation
}

type ProtocolPluginStore interface {
	ListProtocolPlugins(context.Context) ([]ProtocolPlugin, error)
	SaveProtocolPluginDraft(context.Context, ProtocolPluginValidation, int64) (ProtocolPlugin, error)
	PublishProtocolPlugin(context.Context, string, string, int64) (ProtocolPlugin, error)
	RetireProtocolPlugin(context.Context, string, string, int64) (ProtocolPlugin, error)
}

type ProtocolPluginManager struct {
	store   ProtocolPluginStore
	plugins *PluginCatalog
}

func (m *ProtocolPluginManager) WithPluginCatalog(catalog *PluginCatalog) *ProtocolPluginManager {
	m.plugins = catalog
	return m
}

func NewProtocolPluginManager(store ProtocolPluginStore) (*ProtocolPluginManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Protocol Plugin Store is required")
	}
	return &ProtocolPluginManager{store: store}, nil
}

var protocolPluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,95}$`)
var protocolPluginVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

func ValidateProtocolPluginIdentity(id, version string) error {
	if !protocolPluginIDPattern.MatchString(id) || len(version) > 64 || !protocolPluginVersionPattern.MatchString(version) {
		return fmt.Errorf("%w: plugin ID must be a lowercase identifier and version must be an exact semantic version", ErrInvalidArgument)
	}
	core := strings.SplitN(version, "+", 2)[0]
	if parts := strings.SplitN(core, "-", 2); len(parts) == 2 {
		for _, identifier := range strings.Split(parts[1], ".") {
			if len(identifier) > 1 && identifier[0] == '0' && strings.Trim(identifier, "0123456789") == "" {
				return fmt.Errorf("%w: numeric prerelease identifiers cannot have leading zeros", ErrInvalidArgument)
			}
		}
	}
	return nil
}

func ValidateProtocolPlugin(input ProtocolPluginInput) (ProtocolPluginValidation, error) {
	if err := ValidateProtocolPluginIdentity(input.ID, input.Version); err != nil {
		return ProtocolPluginValidation{}, err
	}
	family := publicplugin.ProtocolFamily{ID: "custom/" + input.ID, Name: input.Name, Author: input.Author, Category: publicplugin.ProtocolFamilyCustom}
	if err := family.Validate(); err != nil {
		return ProtocolPluginValidation{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if len(input.Description) > 4096 || strings.TrimSpace(input.Description) != input.Description {
		return ProtocolPluginValidation{}, fmt.Errorf("%w: invalid plugin description", ErrInvalidArgument)
	}
	for _, documentation := range []*publicplugin.Documentation{input.Documentation, input.ClientDocumentation, input.ProviderDocumentation} {
		if documentation != nil {
			if err := documentation.Validate(); err != nil {
				return ProtocolPluginValidation{}, fmt.Errorf("%w: invalid plugin documentation: %w", ErrInvalidArgument, err)
			}
		}
	}
	for _, kind := range []publicplugin.PluginKind{publicplugin.PluginKindClient, publicplugin.PluginKindProvider} {
		merged := packageDocumentation(ProtocolPlugin{Documentation: input.Documentation, ClientDocumentation: input.ClientDocumentation, ProviderDocumentation: input.ProviderDocumentation}, kind)
		if merged != nil {
			if err := merged.Validate(); err != nil {
				return ProtocolPluginValidation{}, fmt.Errorf("%w: invalid merged %s documentation: %w", ErrInvalidArgument, kind, err)
			}
		}
	}
	if client, provider, codeBacked, err := codeExecutorDefinitions(input); err != nil {
		return ProtocolPluginValidation{}, err
	} else if codeBacked {
		return validateCodeProtocolPlugin(input, client, provider)
	}
	// Compile the supplied JSON before normalizing identity, so unknown fields
	// and invalid definitions cannot disappear during normalization.
	client, err := ValidateClientProtocolTemplate(input.ClientDefinition)
	if err != nil {
		return ProtocolPluginValidation{}, fmt.Errorf("client definition: %w", err)
	}
	provider, err := ValidateProtocolTemplate(input.ProviderDefinition)
	if err != nil {
		return ProtocolPluginValidation{}, fmt.Errorf("provider definition: %w", err)
	}
	if _, err := protocolPluginCapabilities(client.Definition, provider.Definition); err != nil {
		return ProtocolPluginValidation{}, err
	}
	digest := sha256.Sum256([]byte(input.ID + "\x00" + input.Version))
	revision := "plugin-" + hex.EncodeToString(digest[:])
	withRevision := func(raw []byte) []byte {
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(raw, &fields)
		fields["revision"], _ = json.Marshal(revision)
		encoded, _ := json.Marshal(fields)
		return encoded
	}
	client, err = ValidateClientProtocolTemplate(withRevision(client.Definition))
	if err != nil {
		return ProtocolPluginValidation{}, err
	}
	provider, err = ValidateProtocolTemplate(withRevision(provider.Definition))
	if err != nil {
		return ProtocolPluginValidation{}, err
	}
	input.ClientDefinition = client.Definition
	input.ProviderDefinition = provider.Definition
	return ProtocolPluginValidation{Input: input, RuntimeRevision: revision, Client: client, Provider: provider}, nil
}

// A shared protocol must be executable in both directions. The provider may
// implement additional operations, but these are not advertised as shared ones.
func protocolPluginCapabilities(clientJSON, providerJSON []byte) ([]string, error) {
	var client customin.Definition
	var provider providertemplate.Definition
	if err := json.Unmarshal(clientJSON, &client); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(providerJSON, &provider); err != nil {
		return nil, err
	}
	kindSupported := false
	for _, kind := range provider.Capability.Kinds {
		kindSupported = kindSupported || kind == client.Request.Kind
	}
	if _, ok := provider.Capability.Operations[client.Request.Operation]; !kindSupported || !ok {
		return nil, fmt.Errorf("%w: upstream implementation must support the protocol's media kind and operation", ErrInvalidArgument)
	}
	return []string{string(client.Request.Kind) + "." + string(client.Request.Operation)}, nil
}

func (m *ProtocolPluginManager) List(ctx context.Context) ([]ProtocolPlugin, error) {
	items, err := m.store.ListProtocolPlugins(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]ProtocolPlugin, len(items))
	for index, item := range items {
		item.ExecutorAvailable = nil
		input := protocolPluginInputFromRecord(item)
		_, _, codeBacked, err := codeExecutorDefinitions(input)
		if err != nil {
			return nil, err
		}
		if codeBacked {
			_, _, err := resolveCodePackage(input, m.plugins)
			if err != nil && !errors.Is(err, ErrPluginExecutorUnavailable) {
				return nil, err
			}
			available := err == nil
			item.ExecutorAvailable = &available
		}
		result[index] = item
	}
	return result, nil
}
func (m *ProtocolPluginManager) SaveDraft(ctx context.Context, input ProtocolPluginInput, expectedVersion int64) (ProtocolPlugin, error) {
	if expectedVersion < 0 {
		return ProtocolPlugin{}, fmt.Errorf("%w: expected_version must not be negative", ErrInvalidArgument)
	}
	validated, err := ValidateProtocolPlugin(input)
	if err != nil {
		return ProtocolPlugin{}, err
	}
	if validated.CodeBacked {
		if _, _, err := resolveCodePackage(validated.Input, m.plugins); err != nil {
			return ProtocolPlugin{}, err
		}
	}
	return m.store.SaveProtocolPluginDraft(ctx, validated, expectedVersion)
}
func (m *ProtocolPluginManager) Publish(ctx context.Context, id, version string, expectedVersion int64) (ProtocolPlugin, error) {
	if err := ValidateProtocolPluginIdentity(id, version); err != nil {
		return ProtocolPlugin{}, err
	}
	if expectedVersion < 1 {
		return ProtocolPlugin{}, fmt.Errorf("%w: expected_version must be positive", ErrInvalidArgument)
	}
	items, err := m.store.ListProtocolPlugins(ctx)
	if err != nil {
		return ProtocolPlugin{}, err
	}
	for _, item := range items {
		if item.ID == id && item.Version == version {
			input := protocolPluginInputFromRecord(item)
			if validated, err := ValidateProtocolPlugin(input); err != nil {
				return ProtocolPlugin{}, err
			} else if validated.CodeBacked {
				if _, _, err := resolveCodePackage(input, m.plugins); err != nil {
					return ProtocolPlugin{}, err
				}
			}
			break
		}
	}
	return m.store.PublishProtocolPlugin(ctx, id, version, expectedVersion)
}
func (m *ProtocolPluginManager) Retire(ctx context.Context, id, version string, expectedVersion int64) (ProtocolPlugin, error) {
	if err := ValidateProtocolPluginIdentity(id, version); err != nil {
		return ProtocolPlugin{}, err
	}
	if expectedVersion < 1 {
		return ProtocolPlugin{}, fmt.Errorf("%w: expected_version must be positive", ErrInvalidArgument)
	}
	return m.store.RetireProtocolPlugin(ctx, id, version, expectedVersion)
}

// CatalogWithProtocolPlugins projects a single durable snapshot on each read.
// The ordinary catalog cursor detects publication/editing between pages.
type CatalogWithProtocolPlugins struct {
	installed *PluginCatalog
	store     ProtocolPluginStore
}

func NewCatalogWithProtocolPlugins(installed *PluginCatalog, store ProtocolPluginStore) *CatalogWithProtocolPlugins {
	return &CatalogWithProtocolPlugins{installed: installed, store: store}
}
func (c *CatalogWithProtocolPlugins) ListPlugins(ctx context.Context, request PluginCatalogRequest) (PluginCatalogPage, error) {
	if c.installed == nil || c.store == nil {
		return PluginCatalogPage{}, ErrPluginCatalogUnavailable
	}
	packages, err := c.store.ListProtocolPlugins(ctx)
	if err != nil {
		return PluginCatalogPage{}, fmt.Errorf("%w: %w", ErrPluginCatalogUnavailable, err)
	}
	descriptors := append([]PluginDescriptor{}, c.installed.descriptors...)
	for _, item := range packages {
		validated, err := ValidateProtocolPlugin(protocolPluginInputFromRecord(item))
		if err != nil {
			return PluginCatalogPage{}, fmt.Errorf("%w: invalid stored protocol plugin: %w", ErrPluginCatalogUnavailable, err)
		}
		if item.RuntimeRevision != validated.RuntimeRevision {
			return PluginCatalogPage{}, fmt.Errorf("%w: stored protocol plugin revision does not match its identity", ErrPluginCatalogUnavailable)
		}
		if validated.CodeBacked {
			projected, err := projectCodePackage(item, c.installed)
			if errors.Is(err, ErrPluginExecutorUnavailable) {
				// Historical packages remain manageable through the raw version list,
				// but cannot advertise executable bindings on this host.
				continue
			}
			if err != nil {
				return PluginCatalogPage{}, err
			}
			for _, descriptor := range projected {
				// A bundled package may have the same identity as its code registration,
				// or advance package version while reusing the installed executor version.
				// Replace the unpackaged native registration instead of leaving a duplicate.
				replaced := false
				for index := range descriptors {
					if descriptors[index].Manifest.Key == descriptor.Manifest.Key ||
						(descriptors[index].PackageID == "" && descriptor.ExecutionKey != nil &&
							descriptors[index].Manifest.Key == *descriptor.ExecutionKey &&
							descriptors[index].baselinePackageVersion() == descriptor.Manifest.Key.Version) {
						descriptors[index] = descriptor
						replaced = true
						break
					}
				}
				if !replaced {
					descriptors = append(descriptors, descriptor)
				}
			}
			continue
		}
		capabilities, err := protocolPluginCapabilities(item.ClientDefinition, item.ProviderDefinition)
		if err != nil {
			return PluginCatalogPage{}, err
		}
		family := &publicplugin.ProtocolFamily{ID: "custom/" + item.ID, Name: item.Name, Author: item.Author, Category: publicplugin.ProtocolFamilyCustom}
		for _, kind := range []publicplugin.PluginKind{publicplugin.PluginKindClient, publicplugin.PluginKindProvider} {
			descriptor := PluginDescriptor{PackageID: item.ID, Origin: "custom", Routes: []string{}, Manifest: publicplugin.Manifest{
				Key: publicplugin.PluginKey{Kind: kind, ID: family.ID, Version: item.Version}, APIVersion: "v1", SchemaVersion: "v1",
				Name: item.Name, Description: item.Description, Lifecycle: publicplugin.Lifecycle(strings.ToLower(item.Status)),
				Capabilities: capabilities, ProtocolFamily: family, Documentation: packageDocumentation(item, kind),
			}}
			descriptor.RuntimeRevision = validated.RuntimeRevision
			if kind == publicplugin.PluginKindClient {
				descriptor.Checksum = hex.EncodeToString(validated.Client.Checksum)
				descriptor.Routes = []string{"/v1/custom/" + item.RuntimeRevision + "/jobs"}
				descriptor.ClientPermission = (intake.ClientProtocolIdentity{Protocol: intake.ClientProtocolCustom, TemplateRevision: item.RuntimeRevision}).PermissionID()
			} else {
				descriptor.Checksum = hex.EncodeToString(validated.Provider.Checksum)
				descriptor.ProviderBinding = &PluginProviderBinding{Protocol: "CUSTOM", AdapterRevision: "custom-json/v1", TemplateRevision: item.RuntimeRevision}
			}
			descriptors = append(descriptors, descriptor)
		}
	}
	catalog, err := newPluginCatalog(descriptors)
	if err != nil {
		return PluginCatalogPage{}, err
	}
	return catalog.ListPlugins(ctx, request)
}
