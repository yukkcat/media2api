package controlplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yukkcat/media2api/internal/intake"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

const (
	MaxPluginCatalogDescriptors = 256
	MaxPluginCatalogCursorBytes = 8192
)

var (
	ErrPluginCatalogChanged     = errors.New("plugin catalog snapshot changed")
	ErrPluginCatalogUnavailable = errors.New("plugin catalog unavailable")
)

// PluginDescriptor describes registered code or declarative plugins. It does
// not prove that another process has loaded the plugin.
type PluginDescriptor struct {
	PackageID              string                  `json:"package_id,omitempty"`
	BaselinePackageVersion string                  `json:"-"`
	ExecutionKey           *publicplugin.PluginKey `json:"execution_key,omitempty"`
	Manifest               publicplugin.Manifest   `json:"manifest"`
	Origin                 string                  `json:"origin"`
	Routes                 []string                `json:"routes"`
	ProviderBinding        *PluginProviderBinding  `json:"provider_binding,omitempty"`
	ClientPermission       string                  `json:"client_permission,omitempty"`
	RuntimeRevision        string                  `json:"runtime_revision,omitempty"`
	Checksum               string                  `json:"checksum,omitempty"`
}

func (descriptor PluginDescriptor) baselinePackageVersion() string {
	if descriptor.BaselinePackageVersion != "" {
		return descriptor.BaselinePackageVersion
	}
	return descriptor.Manifest.Key.Version
}

type PluginProviderBinding struct {
	Protocol         string `json:"protocol"`
	AdapterRevision  string `json:"adapter_revision"`
	TemplateRevision string `json:"template_revision,omitempty"`
}

type PluginCatalogRequest struct {
	Kind  string
	After string
	Limit int
}

type PluginCatalogPage struct {
	Data       []PluginDescriptor
	NextAfter  string
	SnapshotID string
}

type PluginCatalogReader interface {
	ListPlugins(context.Context, PluginCatalogRequest) (PluginCatalogPage, error)
}

// PluginCatalog is an immutable, bounded process-local projection. Construction
// copies the descriptors; each read returns copies and requires no shared lock.
type PluginCatalog struct {
	descriptors []PluginDescriptor
	snapshotID  string
}

var _ PluginCatalogReader = (*PluginCatalog)(nil)

// validateChannelBinding only accepts published code Providers installed in
// this process. Protocol names alone cannot select a concrete plugin revision.
func (catalog *PluginCatalog) validateChannelBinding(protocol, adapterRevision string) error {
	if catalog == nil || catalog.snapshotID == "" {
		return ErrProviderConfigUnavailable
	}
	for _, descriptor := range catalog.descriptors {
		binding := descriptor.ProviderBinding
		if descriptor.Manifest.Key.Kind == publicplugin.PluginKindProvider &&
			descriptor.Manifest.Lifecycle == publicplugin.LifecyclePublished &&
			binding != nil && binding.Protocol == protocol && binding.AdapterRevision == adapterRevision {
			return nil
		}
	}
	return fmt.Errorf("%w: adapter_revision must match a published registered Provider plugin and Channel protocol", ErrInvalidArgument)
}

func NewPluginCatalog(descriptors []PluginDescriptor) (*PluginCatalog, error) {
	if len(descriptors) > MaxPluginCatalogDescriptors {
		return nil, fmt.Errorf("%w: plugin catalog exceeds %d descriptors", ErrInvalidArgument, MaxPluginCatalogDescriptors)
	}
	return newPluginCatalog(descriptors)
}

func newPluginCatalog(descriptors []PluginDescriptor) (*PluginCatalog, error) {
	catalog := &PluginCatalog{descriptors: make([]PluginDescriptor, len(descriptors))}
	// Registration origins remain separate even when publishers declare the
	// same family ID. Within one origin the display metadata must agree.
	type familyIdentity struct{ origin, id string }
	families := make(map[familyIdentity]publicplugin.ProtocolFamily)
	for index, descriptor := range descriptors {
		if err := validatePluginDescriptor(descriptor); err != nil {
			return nil, fmt.Errorf("%w: plugin descriptor %d: %w", ErrInvalidArgument, index, err)
		}
		if family := descriptor.Manifest.ProtocolFamily; family != nil {
			identity := familyIdentity{origin: descriptor.Origin, id: family.ID}
			if previous, exists := families[identity]; exists && previous != *family {
				return nil, fmt.Errorf("%w: inconsistent protocol family metadata for %q in origin %q", ErrInvalidArgument, family.ID, descriptor.Origin)
			}
			families[identity] = *family
		}
		copy := clonePluginDescriptor(descriptor)
		slices.Sort(copy.Manifest.Capabilities)
		slices.Sort(copy.Routes)
		catalog.descriptors[index] = copy
	}
	slices.SortFunc(catalog.descriptors, func(a, b PluginDescriptor) int {
		return compareCatalogPluginKey(a.Manifest.Key, b.Manifest.Key)
	})
	for index := 1; index < len(catalog.descriptors); index++ {
		if catalog.descriptors[index-1].Manifest.Key == catalog.descriptors[index].Manifest.Key {
			return nil, fmt.Errorf("%w: duplicate plugin identity", ErrInvalidArgument)
		}
	}
	encoded, err := json.Marshal(catalog.descriptors)
	if err != nil {
		return nil, fmt.Errorf("encode plugin catalog: %w", err)
	}
	digest := sha256.Sum256(encoded)
	catalog.snapshotID = hex.EncodeToString(digest[:])
	return catalog, nil
}

func (catalog *PluginCatalog) ListPlugins(ctx context.Context, request PluginCatalogRequest) (PluginCatalogPage, error) {
	if err := ctx.Err(); err != nil {
		return PluginCatalogPage{}, err
	}
	if catalog == nil || catalog.snapshotID == "" {
		return PluginCatalogPage{}, ErrPluginCatalogUnavailable
	}
	if request.Kind != "" && !publicplugin.PluginKind(request.Kind).Valid() {
		return PluginCatalogPage{}, fmt.Errorf("%w: plugin kind must be client or provider", ErrInvalidArgument)
	}
	limit := request.Limit
	if limit == 0 {
		limit = DefaultPageLimit
	}
	if limit < 1 || limit > MaxPageLimit {
		return PluginCatalogPage{}, fmt.Errorf("%w: plugin page limit must be between 1 and %d", ErrInvalidArgument, MaxPageLimit)
	}
	start := 0
	if request.After != "" {
		cursor, err := decodePluginCatalogCursor(request.After)
		if err != nil {
			return PluginCatalogPage{}, err
		}
		if cursor.Kind != request.Kind || (request.Kind != "" && string(cursor.LastKey.Kind) != request.Kind) {
			return PluginCatalogPage{}, fmt.Errorf("%w: plugin cursor kind does not match filter", ErrInvalidArgument)
		}
		if cursor.SnapshotID != catalog.snapshotID {
			return PluginCatalogPage{}, ErrPluginCatalogChanged
		}
		index, found := slices.BinarySearchFunc(catalog.descriptors, cursor.LastKey, func(descriptor PluginDescriptor, key publicplugin.PluginKey) int {
			return compareCatalogPluginKey(descriptor.Manifest.Key, key)
		})
		if !found {
			return PluginCatalogPage{}, fmt.Errorf("%w: plugin cursor identity does not exist", ErrInvalidArgument)
		}
		start = index + 1
	}
	page := PluginCatalogPage{Data: make([]PluginDescriptor, 0, limit), SnapshotID: catalog.snapshotID}
	for _, descriptor := range catalog.descriptors[start:] {
		if err := ctx.Err(); err != nil {
			return PluginCatalogPage{}, err
		}
		if request.Kind != "" && string(descriptor.Manifest.Key.Kind) != request.Kind {
			continue
		}
		if len(page.Data) == limit {
			cursor := pluginCatalogCursor{SnapshotID: catalog.snapshotID, Kind: request.Kind, LastKey: page.Data[len(page.Data)-1].Manifest.Key}
			encoded, err := json.Marshal(cursor)
			if err != nil {
				return PluginCatalogPage{}, fmt.Errorf("encode plugin cursor: %w", err)
			}
			page.NextAfter = base64.RawURLEncoding.EncodeToString(encoded)
			break
		}
		page.Data = append(page.Data, clonePluginDescriptor(descriptor))
	}
	return page, nil
}

type pluginCatalogCursor struct {
	SnapshotID string                 `json:"snapshot_id"`
	Kind       string                 `json:"kind"`
	LastKey    publicplugin.PluginKey `json:"last_key"`
}

func decodePluginCatalogCursor(value string) (pluginCatalogCursor, error) {
	invalid := func() (pluginCatalogCursor, error) {
		return pluginCatalogCursor{}, fmt.Errorf("%w: invalid plugin cursor", ErrInvalidArgument)
	}
	if len(value) > MaxPluginCatalogCursorBytes {
		return invalid()
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || base64.RawURLEncoding.EncodeToString(raw) != value {
		return invalid()
	}
	var cursor pluginCatalogCursor
	if err := json.Unmarshal(raw, &cursor); err != nil {
		return invalid()
	}
	// Cursors are opaque server-produced values. Requiring the canonical
	// encoding rejects duplicate/unknown JSON fields and noncanonical aliases.
	canonical, err := json.Marshal(cursor)
	if err != nil || !bytes.Equal(raw, canonical) || cursor.LastKey.Validate() != nil {
		return invalid()
	}
	if cursor.Kind != "" && !publicplugin.PluginKind(cursor.Kind).Valid() {
		return invalid()
	}
	digest, err := hex.DecodeString(cursor.SnapshotID)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != cursor.SnapshotID {
		return invalid()
	}
	return cursor, nil
}

func validatePluginDescriptor(descriptor PluginDescriptor) error {
	if descriptor.PackageID != "" {
		if err := ValidateProtocolPluginIdentity(descriptor.PackageID, descriptor.Manifest.Key.Version); err != nil {
			return err
		}
	}
	if descriptor.ExecutionKey != nil {
		if err := descriptor.ExecutionKey.Validate(); err != nil {
			return err
		}
		if descriptor.ExecutionKey.Kind != descriptor.Manifest.Key.Kind || descriptor.PackageID == "" {
			return errors.New("invalid package executor identity")
		}
	}
	if len(descriptor.Manifest.Capabilities) > 64 {
		return errors.New("plugin capabilities exceed 64 entries")
	}
	if err := descriptor.Manifest.Validate(); err != nil {
		return err
	}
	for _, value := range append([]string{descriptor.Manifest.Key.ID, descriptor.Manifest.Key.Version, descriptor.Manifest.Name, descriptor.Manifest.Description}, descriptor.Manifest.Capabilities...) {
		if !utf8.ValidString(value) {
			return errors.New("plugin metadata must be valid UTF-8")
		}
	}
	if descriptor.Origin != "builtin" && descriptor.Origin != "trusted" && descriptor.Origin != "custom" {
		return errors.New("plugin origin must be builtin, trusted, or custom")
	}
	if len(descriptor.Routes) > 32 {
		return errors.New("plugin routes exceed 32 entries")
	}
	seenRoutes := make(map[string]struct{}, len(descriptor.Routes))
	for _, route := range descriptor.Routes {
		if !validPluginCatalogText(route, 512) {
			return errors.New("plugin route must contain 1 to 512 trimmed UTF-8 bytes without control characters")
		}
		if _, duplicate := seenRoutes[route]; duplicate {
			return errors.New("plugin route is duplicated")
		}
		seenRoutes[route] = struct{}{}
	}
	if descriptor.Manifest.Key.Kind == publicplugin.PluginKindClient {
		if descriptor.ProviderBinding != nil {
			return errors.New("client plugin cannot have a provider binding")
		}
		if descriptor.ClientPermission != "" && !intake.ValidProtocolPermission(descriptor.ClientPermission) {
			return errors.New("invalid client plugin permission")
		}
		return nil
	}
	if descriptor.ClientPermission != "" {
		return errors.New("provider plugin cannot have a client permission")
	}
	if len(descriptor.Routes) != 0 || descriptor.ProviderBinding == nil {
		return errors.New("provider plugin requires a binding and cannot have client routes")
	}
	binding := descriptor.ProviderBinding
	if binding.Protocol != "OPENAI" && binding.Protocol != "MEDIA2API" && binding.Protocol != "GEMINI" && binding.Protocol != "CUSTOM" {
		return errors.New("provider protocol must be OPENAI, MEDIA2API, GEMINI, or CUSTOM")
	}
	if !validPluginCatalogText(binding.AdapterRevision, 256) {
		return errors.New("provider adapter revision must contain 1 to 256 trimmed UTF-8 bytes without control characters")
	}
	if binding.TemplateRevision != "" && (binding.Protocol != "CUSTOM" || binding.AdapterRevision != "custom-json/v1" || !validPluginCatalogText(binding.TemplateRevision, 128)) {
		return errors.New("invalid template provider binding")
	}
	return nil
}

func validPluginCatalogText(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && strings.TrimSpace(value) == value && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) == -1
}

func clonePluginDescriptor(descriptor PluginDescriptor) PluginDescriptor {
	if descriptor.ExecutionKey != nil {
		key := *descriptor.ExecutionKey
		descriptor.ExecutionKey = &key
	}
	descriptor.Manifest = publicplugin.CloneManifest(descriptor.Manifest)
	descriptor.Routes = append([]string{}, descriptor.Routes...)
	if descriptor.ProviderBinding != nil {
		binding := *descriptor.ProviderBinding
		descriptor.ProviderBinding = &binding
	}
	return descriptor
}

func compareCatalogPluginKey(a, b publicplugin.PluginKey) int {
	if comparison := strings.Compare(string(a.Kind), string(b.Kind)); comparison != 0 {
		return comparison
	}
	if comparison := strings.Compare(a.ID, b.ID); comparison != 0 {
		return comparison
	}
	return strings.Compare(a.Version, b.Version)
}
