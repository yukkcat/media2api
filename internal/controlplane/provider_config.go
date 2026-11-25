package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/yukkcat/media2api/internal/idgen"
)

var (
	ErrChannelConflict           = errors.New("Channel conflicts with an existing record")
	ErrCredentialConflict        = errors.New("Credential conflicts with an existing record")
	ErrTenantNotFound            = errors.New("Tenant was not found")
	ErrChannelNotFound           = errors.New("Channel was not found")
	ErrCredentialNotFound        = errors.New("Credential was not found")
	ErrChannelVersionConflict    = errors.New("Channel configuration version has changed")
	ErrCredentialVersionConflict = errors.New("Credential configuration version has changed")
	ErrProviderConfigUnavailable = errors.New("Provider configuration is temporarily unavailable")
)

// ProviderConfigStore is the write-side seam for upstream Channel and
// Credential metadata. Implementations must persist the encrypted envelope,
// never the plaintext secret, and must enforce Tenant/Channel ownership in
// the same database transaction as the insert.
type ProviderConfigStore interface {
	CreateChannel(context.Context, ChannelCreate, string) (ChannelRecord, error)
	CreateCredential(context.Context, CredentialCreate, string, []byte) (CredentialRecord, error)
	UpdateChannel(context.Context, ChannelConfigUpdate) (ChannelRecord, error)
	UpdateChannelStatus(context.Context, ChannelStatusUpdate) (ChannelRecord, error)
	UpdateCredentialStatus(context.Context, CredentialStatusUpdate) (CredentialRecord, error)
}

// Status updates serialize the version check, state transition, and audit in
// the store. They do not change routes, frozen Attempts, or Credential secrets.
type ChannelStatusUpdate struct {
	TenantID        string
	ChannelID       string
	Status          string
	ExpectedVersion int64
	Actor           string
	Reason          string
}

// ChannelConfigUpdate changes the mutable connection metadata of a Channel.
// Protocol may be changed together with AdapterRevision as one versioned
// migration. The store republishes active model revisions so accepted Jobs and
// Attempts retain their frozen provider identity.
type ChannelConfigUpdate struct {
	Credential       *ChannelCredentialChange
	TenantID         string
	ChannelID        string
	Name             *string
	BaseURL          *string
	Protocol         *string
	AdapterRevision  *string
	TemplateRevision *string
	PluginID         *string
	PluginVersion    *string
	Priority         *int
	Weight           *int
	// ApplyRoutingToModels copies the resulting channel defaults to every
	// active model route currently bound to this channel. It is deliberately
	// explicit so changing a channel default does not overwrite model-level
	// overrides by accident.
	ApplyRoutingToModels bool
	MaxRemoteOperations  *int
	ExpectedVersion      int64
	Actor                string
	Reason               string
	plugins              *PluginCatalog
}

// ChannelCredentialChange is write-only. Rotation allocates a new identity so
// polling existing remote tasks can still resolve their original credential.
type ChannelCredentialChange struct {
	Secret               []byte
	ReplacesCredentialID string
	ExpectedVersion      int64
}

type SealedChannelCredential struct {
	ID                   string
	KeyVersion           string
	Envelope             []byte
	ReplacesCredentialID string
	ExpectedVersion      int64
}

type ChannelCredentialStore interface {
	UpdateChannelWithCredential(context.Context, ChannelConfigUpdate, SealedChannelCredential) (ChannelRecord, error)
}

// ValidateAdapterBinding uses only the manager's immutable startup catalog.
// The catalog is private so HTTP input cannot supply trusted binding evidence.
func (request ChannelConfigUpdate) ValidateAdapterBinding(protocol string) error {
	if request.AdapterRevision == nil {
		return nil
	}
	if protocol == "CUSTOM" && *request.AdapterRevision == "custom-json/v1" {
		// The store validates the exact published package while holding its row lock.
		return nil
	}
	return request.plugins.validateChannelBinding(protocol, *request.AdapterRevision)
}

type CredentialStatusUpdate struct {
	TenantID        string
	ChannelID       string
	CredentialID    string
	Status          string
	ExpectedVersion int64
	Actor           string
	Reason          string
}

// CredentialSealer keeps the encryption implementation outside the domain
// manager. The manager still owns the associated-data identity and therefore
// cannot accidentally seal a Credential for another Channel.
type CredentialSealer interface {
	Seal(version string, plaintext, associatedData []byte) ([]byte, error)
}

type ChannelCreate struct {
	TenantID            string
	Name                string
	Protocol            string
	AdapterRevision     string
	TemplateRevision    string
	PluginID            string
	PluginVersion       string
	BaseURL             *string
	Status              string
	Priority            int
	Weight              int
	MaxRemoteOperations int
	InitialCredential   *InitialChannelCredential
	plugins             *PluginCatalog
}

// InitialChannelCredential is write-only. The manager strips plaintext before
// calling the transactional persistence seam.
type InitialChannelCredential struct {
	Config CredentialCreate
	Secret []byte
}

type ChannelSetupStore interface {
	CreateChannelWithCredential(context.Context, ChannelCreate, string, CredentialCreate, string, []byte) (ChannelRecord, error)
}

type CredentialCreate struct {
	TenantID   string
	ChannelID  string
	Name       string
	KeyVersion string
	Status     string
	Priority   int
	Weight     int
}

// ProviderConfigManager validates operator input, allocates canonical IDs,
// and seals Credential material before handing it to the PostgreSQL adapter.
// It is deliberately off the client request hot path.
type ProviderConfigManager struct {
	store      ProviderConfigStore
	ids        idgen.Generator
	sealer     CredentialSealer
	keyVersion string
	plugins    *PluginCatalog
}

func NewProviderConfigManager(store ProviderConfigStore, ids idgen.Generator, sealer CredentialSealer, keyVersion string, plugins ...*PluginCatalog) (*ProviderConfigManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Provider Config Store is required")
	}
	if ids == nil {
		return nil, fmt.Errorf("Provider Config ID generator is required")
	}
	if strings.TrimSpace(keyVersion) == "" {
		return nil, fmt.Errorf("Provider Credential key version is required")
	}
	manager := &ProviderConfigManager{store: store, ids: ids, sealer: sealer, keyVersion: strings.TrimSpace(keyVersion)}
	if len(plugins) > 1 {
		return nil, fmt.Errorf("only one Provider Plugin Catalog is allowed")
	}
	if len(plugins) == 1 {
		manager.plugins = plugins[0]
	}
	return manager, nil
}

func (manager *ProviderConfigManager) CreateChannel(ctx context.Context, request ChannelCreate) (ChannelRecord, error) {
	if manager == nil || manager.store == nil || manager.ids == nil {
		return ChannelRecord{}, ErrProviderConfigUnavailable
	}
	normalized, err := normalizeChannelCreate(request)
	if err != nil {
		return ChannelRecord{}, err
	}
	if normalized.AdapterRevision != "" && (normalized.Protocol != "CUSTOM" || normalized.AdapterRevision != "custom-json/v1" || normalized.TemplateRevision == "") {
		if err := manager.plugins.validateChannelBinding(normalized.Protocol, normalized.AdapterRevision); err != nil {
			return ChannelRecord{}, err
		}
	}
	normalized.plugins = manager.plugins
	publicID, err := manager.ids.New(string(IDChannel))
	if err != nil {
		return ChannelRecord{}, fmt.Errorf("generate Channel ID: %w", err)
	}
	rawID, err := DecodeID(publicID, IDChannel)
	if err != nil {
		return ChannelRecord{}, fmt.Errorf("decode generated Channel ID: %w", err)
	}
	initial := normalized.InitialCredential
	normalized.InitialCredential = nil
	if initial == nil {
		return manager.store.CreateChannel(ctx, normalized, rawID)
	}
	defer func() {
		for i := range initial.Secret {
			initial.Secret[i] = 0
		}
	}()
	store, ok := manager.store.(ChannelSetupStore)
	if !ok || manager.sealer == nil {
		return ChannelRecord{}, ErrProviderConfigUnavailable
	}
	config := initial.Config
	config.TenantID, config.ChannelID = normalized.TenantID, rawID
	credential, credentialID, envelope, err := manager.prepareCredential(config, initial.Secret)
	if err != nil {
		return ChannelRecord{}, err
	}
	return store.CreateChannelWithCredential(ctx, normalized, rawID, credential, credentialID, envelope)
}

func (manager *ProviderConfigManager) CreateCredential(ctx context.Context, request CredentialCreate, secret []byte) (CredentialRecord, error) {
	if manager == nil || manager.store == nil || manager.ids == nil {
		return CredentialRecord{}, ErrProviderConfigUnavailable
	}
	if manager.sealer == nil {
		return CredentialRecord{}, ErrProviderConfigUnavailable
	}
	normalized, rawID, envelope, err := manager.prepareCredential(request, secret)
	if err != nil {
		return CredentialRecord{}, err
	}
	return manager.store.CreateCredential(ctx, normalized, rawID, envelope)
}

func (manager *ProviderConfigManager) prepareCredential(request CredentialCreate, secret []byte) (CredentialCreate, string, []byte, error) {
	normalized, err := normalizeCredentialCreate(request, manager.keyVersion, secret)
	if err != nil {
		return CredentialCreate{}, "", nil, err
	}
	publicID, err := manager.ids.New(string(IDCredential))
	if err != nil {
		return CredentialCreate{}, "", nil, fmt.Errorf("generate Credential ID: %w", err)
	}
	rawID, err := DecodeID(publicID, IDCredential)
	if err != nil {
		return CredentialCreate{}, "", nil, fmt.Errorf("decode generated Credential ID: %w", err)
	}
	envelope, err := manager.sealer.Seal(normalized.KeyVersion, secret, credentialAssociatedData(normalized.TenantID, normalized.ChannelID, rawID))
	if err != nil {
		return CredentialCreate{}, "", nil, fmt.Errorf("seal Credential secret: %w", err)
	}
	return normalized, rawID, envelope, nil
}

func normalizeChannelCreate(request ChannelCreate) (ChannelCreate, error) {
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.Name = strings.TrimSpace(request.Name)
	request.Protocol = strings.ToUpper(strings.TrimSpace(request.Protocol))
	request.AdapterRevision = strings.TrimSpace(request.AdapterRevision)
	request.TemplateRevision = strings.TrimSpace(request.TemplateRevision)
	request.PluginID = strings.TrimSpace(request.PluginID)
	request.PluginVersion = strings.TrimSpace(request.PluginVersion)
	if err := validateChannelPackageIdentity(request.PluginID, request.PluginVersion); err != nil {
		return ChannelCreate{}, err
	}
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	if request.Status == "" {
		request.Status = "ACTIVE"
	}
	if request.Weight == 0 {
		request.Weight = 1
	}
	if request.TenantID == "" {
		return ChannelCreate{}, fmt.Errorf("%w: Tenant ID is required", ErrInvalidArgument)
	}
	if request.Name == "" || len(request.Name) > 128 {
		return ChannelCreate{}, fmt.Errorf("%w: Channel name must contain 1 to 128 characters", ErrInvalidArgument)
	}
	switch request.Protocol {
	case "FAKE", "OPENAI", "MEDIA2API", "GEMINI", "CUSTOM":
	default:
		return ChannelCreate{}, fmt.Errorf("%w: unsupported Channel protocol", ErrInvalidArgument)
	}
	if request.AdapterRevision != "" && !validPluginCatalogText(request.AdapterRevision, 256) {
		return ChannelCreate{}, fmt.Errorf("%w: adapter_revision must contain 1 to 256 bytes without control characters", ErrInvalidArgument)
	}
	if request.TemplateRevision != "" && (!validPluginCatalogText(request.TemplateRevision, 128) || request.Protocol != "CUSTOM" || request.AdapterRevision != "custom-json/v1") {
		return ChannelCreate{}, fmt.Errorf("%w: template_revision requires a custom protocol plugin", ErrInvalidArgument)
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return ChannelCreate{}, fmt.Errorf("%w: Channel status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	if request.MaxRemoteOperations < 0 || request.MaxRemoteOperations > 1_000_000 {
		return ChannelCreate{}, fmt.Errorf("%w: max_remote_operations must be between 0 and 1000000", ErrInvalidArgument)
	}
	if request.Priority < 0 || request.Priority > 1_000_000 {
		return ChannelCreate{}, fmt.Errorf("%w: priority must be between 0 and 1000000", ErrInvalidArgument)
	}
	if request.Weight < 1 || request.Weight > 1_000_000 {
		return ChannelCreate{}, fmt.Errorf("%w: weight must be between 1 and 1000000", ErrInvalidArgument)
	}
	if request.BaseURL != nil {
		value := strings.TrimSpace(*request.BaseURL)
		if value == "" || len(value) > 2048 {
			return ChannelCreate{}, fmt.Errorf("%w: base_url must be a non-empty URL", ErrInvalidArgument)
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ChannelCreate{}, fmt.Errorf("%w: base_url must be an absolute HTTP(S) URL without user information", ErrInvalidArgument)
		}
		request.BaseURL = &value
	}
	return request, nil
}

func normalizeChannelConfigUpdate(request ChannelConfigUpdate) (ChannelConfigUpdate, error) {
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.ChannelID = strings.TrimSpace(request.ChannelID)
	if request.Priority != nil && (*request.Priority < 0 || *request.Priority > 1_000_000) {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: priority must be between 0 and 1000000", ErrInvalidArgument)
	}
	if request.Weight != nil && (*request.Weight < 1 || *request.Weight > 1_000_000) {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: weight must be between 1 and 1000000", ErrInvalidArgument)
	}
	if request.Protocol != nil {
		value := strings.ToUpper(strings.TrimSpace(*request.Protocol))
		switch value {
		case "FAKE", "OPENAI", "MEDIA2API", "GEMINI", "CUSTOM":
		default:
			return ChannelConfigUpdate{}, fmt.Errorf("%w: unsupported Channel protocol", ErrInvalidArgument)
		}
		request.Protocol = &value
	}
	if request.Name != nil {
		value := strings.TrimSpace(*request.Name)
		if value == "" || len(value) > 128 {
			return ChannelConfigUpdate{}, fmt.Errorf("%w: Channel name must contain 1 to 128 characters", ErrInvalidArgument)
		}
		request.Name = &value
	}
	if request.BaseURL != nil {
		value := strings.TrimSpace(*request.BaseURL)
		if value == "" || len(value) > 2048 {
			return ChannelConfigUpdate{}, fmt.Errorf("%w: base_url must be a non-empty URL", ErrInvalidArgument)
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.User != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return ChannelConfigUpdate{}, fmt.Errorf("%w: base_url must be an absolute HTTP(S) URL without user information", ErrInvalidArgument)
		}
		request.BaseURL = &value
	}
	if request.AdapterRevision != nil {
		value := strings.TrimSpace(*request.AdapterRevision)
		if !validPluginCatalogText(value, 256) {
			return ChannelConfigUpdate{}, fmt.Errorf("%w: adapter_revision must contain 1 to 256 bytes without control characters", ErrInvalidArgument)
		}
		request.AdapterRevision = &value
	}
	if request.MaxRemoteOperations != nil && (*request.MaxRemoteOperations < 0 || *request.MaxRemoteOperations > 1_000_000) {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: max_remote_operations must be between 0 and 1000000", ErrInvalidArgument)
	}
	if request.TemplateRevision != nil {
		value := strings.TrimSpace(*request.TemplateRevision)
		if value != "" && !validPluginCatalogText(value, 128) {
			return ChannelConfigUpdate{}, fmt.Errorf("%w: invalid template_revision", ErrInvalidArgument)
		}
		request.TemplateRevision = &value
	}
	var err error
	request.TenantID, request.ChannelID, err = normalizeProviderStatusIDs(request.TenantID, request.ChannelID)
	if err != nil {
		return ChannelConfigUpdate{}, err
	}
	if request.ExpectedVersion < 1 {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: expected_version must be at least 1", ErrInvalidArgument)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	if (request.PluginID == nil) != (request.PluginVersion == nil) {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: plugin_id and plugin_version must be supplied together", ErrInvalidArgument)
	}
	if request.PluginID != nil {
		id, version := strings.TrimSpace(*request.PluginID), strings.TrimSpace(*request.PluginVersion)
		if err := validateChannelPackageIdentity(id, version); err != nil {
			return ChannelConfigUpdate{}, err
		}
		request.PluginID, request.PluginVersion = &id, &version
	}
	if request.Name == nil && request.BaseURL == nil && request.Protocol == nil && request.AdapterRevision == nil && request.TemplateRevision == nil && request.PluginID == nil && request.MaxRemoteOperations == nil && request.Priority == nil && request.Weight == nil && request.Credential == nil && !request.ApplyRoutingToModels {
		return ChannelConfigUpdate{}, fmt.Errorf("%w: at least one Channel field must be supplied", ErrInvalidArgument)
	}
	return request, nil
}

func normalizeCredentialCreate(request CredentialCreate, defaultKeyVersion string, secret []byte) (CredentialCreate, error) {
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.ChannelID = strings.TrimSpace(request.ChannelID)
	request.Name = strings.TrimSpace(request.Name)
	request.KeyVersion = strings.TrimSpace(request.KeyVersion)
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))
	if request.Status == "" {
		request.Status = "ACTIVE"
	}
	if request.KeyVersion == "" {
		request.KeyVersion = defaultKeyVersion
	}
	if request.TenantID == "" || request.ChannelID == "" {
		return CredentialCreate{}, fmt.Errorf("%w: Tenant ID and Channel ID are required", ErrInvalidArgument)
	}
	if request.Name == "" || len(request.Name) > 128 {
		return CredentialCreate{}, fmt.Errorf("%w: Credential name must contain 1 to 128 characters", ErrInvalidArgument)
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return CredentialCreate{}, fmt.Errorf("%w: Credential status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	// A Channel has one current upstream Key. Keep historical columns at their
	// canonical values so legacy callers cannot reintroduce Key scheduling.
	request.Priority = 0
	request.Weight = 1
	if len(secret) == 0 || len(secret) > 16<<20 {
		return CredentialCreate{}, fmt.Errorf("%w: secret must contain 1 to 16777216 bytes", ErrInvalidArgument)
	}
	return request, nil
}

func credentialAssociatedData(tenantID, channelID, credentialID string) []byte {
	return []byte(tenantID + "\x00" + channelID + "\x00" + credentialID)
}

// A package reference identifies display data and the exact declared executor;
// the private catalog evidence is populated only by ProviderConfigManager.
func (request ChannelCreate) ValidatePackageBinding(input ProtocolPluginInput, protocol, adapter string) error {
	return ValidateCodePackageBinding(input, request.plugins, protocol, adapter)
}

func (request ChannelConfigUpdate) ValidatePackageBinding(input ProtocolPluginInput, protocol, adapter string) error {
	return ValidateCodePackageBinding(input, request.plugins, protocol, adapter)
}

func validateChannelPackageIdentity(id, version string) error {
	if (id == "") != (version == "") {
		return fmt.Errorf("%w: plugin_id and plugin_version must be supplied together", ErrInvalidArgument)
	}
	if id == "" {
		return nil
	}
	return ValidateProtocolPluginIdentity(id, version)
}
