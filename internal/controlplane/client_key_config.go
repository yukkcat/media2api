package controlplane

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	providersecrets "github.com/yukkcat/media2api/internal/provider/secrets"
)

var (
	ErrClientKeyConflict          = errors.New("Client Key conflicts with an existing record")
	ErrClientKeyModelNotFound     = errors.New("Client Key Public Model grant was not found")
	ErrClientKeyConfigUnavailable = errors.New("Client Key configuration is temporarily unavailable")
	ErrClientKeyNotFound          = errors.New("Client Key was not found")
	ErrClientKeyVersionConflict   = errors.New("Client Key configuration version has changed")
)

// ClientKeyConfigManager owns caller-credential generation and policy
// validation. It is intentionally outside the client request hot path.
type ClientKeyConfigManagerImpl struct {
	store   ClientKeyConfigStore
	ids     idgen.Generator
	pepper  []byte
	reveal  []byte
	plugins PluginCatalogReader
}

const clientKeySecretVersion = "v1"

func (manager *ClientKeyConfigManagerImpl) WithPluginCatalog(catalog PluginCatalogReader) *ClientKeyConfigManagerImpl {
	manager.plugins = catalog
	return manager
}

func (manager *ClientKeyConfigManagerImpl) validateProtocols(ctx context.Context, mode string, allowed []string) error {
	if mode != "SELECTED" {
		return nil
	}
	if manager.plugins == nil {
		return ErrClientKeyConfigUnavailable
	}
	available := make(map[string]bool)
	request := PluginCatalogRequest{Kind: "client", Limit: MaxPageLimit}
	for pages := 0; ; pages++ {
		if pages > MaxPluginCatalogDescriptors {
			return ErrClientKeyConfigUnavailable
		}
		page, err := manager.plugins.ListPlugins(ctx, request)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrClientKeyConfigUnavailable, err)
		}
		for _, plugin := range page.Data {
			if plugin.Manifest.Lifecycle == "published" && plugin.ClientPermission != "" {
				available[plugin.ClientPermission] = true
			}
		}
		if page.NextAfter == "" {
			break
		}
		request.After = page.NextAfter
	}
	for _, permission := range allowed {
		if !available[permission] {
			return fmt.Errorf("%w: selected protocol is not published or installed", ErrInvalidArgument)
		}
	}
	return nil
}

func NewClientKeyConfigManager(store ClientKeyConfigStore, ids idgen.Generator, pepper []byte) (*ClientKeyConfigManagerImpl, error) {
	if store == nil {
		return nil, fmt.Errorf("Client Key Config Store is required")
	}
	if ids == nil {
		return nil, fmt.Errorf("Client Key Config ID generator is required")
	}
	if _, err := clientkey.Hash(pepper, "client-key-manager-validation"); err != nil {
		return nil, err
	}
	revealInput := append([]byte("media2api:client-key-reveal:"), pepper...)
	revealKey := sha256.Sum256(revealInput)
	return &ClientKeyConfigManagerImpl{store: store, ids: ids, pepper: append([]byte(nil), pepper...), reveal: append([]byte(nil), revealKey[:]...)}, nil
}

func (manager *ClientKeyConfigManagerImpl) CreateClientKey(ctx context.Context, request ClientKeyCreate) (CreatedClientKey, error) {
	if manager == nil || manager.store == nil || manager.ids == nil || len(manager.pepper) == 0 {
		return CreatedClientKey{}, ErrClientKeyConfigUnavailable
	}
	normalized, modelIDs, err := normalizeClientKeyCreate(request)
	if err != nil {
		return CreatedClientKey{}, err
	}
	if err := manager.validateProtocols(ctx, normalized.ProtocolMode, normalized.AllowedProtocols); err != nil {
		return CreatedClientKey{}, err
	}
	publicID, err := manager.ids.New(string(IDClientKey))
	if err != nil {
		return CreatedClientKey{}, fmt.Errorf("generate Client Key ID: %w", err)
	}
	rawID, err := DecodeID(publicID, IDClientKey)
	if err != nil {
		return CreatedClientKey{}, fmt.Errorf("decode generated Client Key ID: %w", err)
	}
	generated, err := clientkey.Generate(manager.pepper)
	if err != nil {
		return CreatedClientKey{}, fmt.Errorf("generate Client Key: %w", err)
	}
	envelope, err := providersecrets.Seal(manager.reveal, clientKeySecretVersion, []byte(generated.Token), clientKeySecretAAD(normalized.TenantID, rawID))
	if err != nil {
		return CreatedClientKey{}, fmt.Errorf("protect Client Key: %w", err)
	}
	var record ClientKeyRecord
	if store, ok := manager.store.(ClientKeySecretStore); ok {
		record, err = store.CreateClientKeyWithSecret(ctx, normalized, rawID, generated.KeyPrefix, generated.SecretHash[:], envelope, clientKeySecretVersion, modelIDs)
	} else {
		record, err = manager.store.CreateClientKey(ctx, normalized, rawID, generated.KeyPrefix, generated.SecretHash[:], modelIDs)
	}
	if err != nil {
		return CreatedClientKey{}, err
	}
	return CreatedClientKey{Record: record, Token: generated.Token}, nil
}

// RevealClientKey decrypts the stored envelope only after the operator API has
// authenticated the caller. The plaintext never enters list/catalog responses.
func (manager *ClientKeyConfigManagerImpl) RevealClientKey(ctx context.Context, request ClientKeySecretRequest) (string, error) {
	if manager == nil || manager.store == nil || len(manager.reveal) == 0 {
		return "", ErrClientKeyConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	tenantID, err := normalizeRawID(request.TenantID, IDTenant)
	if err != nil {
		return "", fmt.Errorf("%w: Tenant ID is invalid", ErrInvalidArgument)
	}
	clientKeyID, err := normalizeRawID(request.ClientKeyID, IDClientKey)
	if err != nil {
		return "", fmt.Errorf("%w: Client Key ID is invalid", ErrInvalidArgument)
	}
	store, ok := manager.store.(ClientKeySecretStore)
	if !ok {
		return "", ErrClientKeySecretUnavailable
	}
	envelope, version, err := store.GetClientKeySecret(ctx, tenantID, clientKeyID)
	if err != nil {
		return "", err
	}
	if len(envelope) == 0 || strings.TrimSpace(version) == "" {
		return "", ErrClientKeySecretUnavailable
	}
	plaintext, err := providersecrets.Open(manager.reveal, version, envelope, clientKeySecretAAD(tenantID, clientKeyID))
	if err != nil {
		return "", ErrClientKeySecretUnavailable
	}
	if len(plaintext) == 0 {
		return "", ErrClientKeySecretUnavailable
	}
	return string(plaintext), nil
}

func clientKeySecretAAD(tenantID, clientKeyID string) []byte {
	return []byte("client-key:" + tenantID + ":" + clientKeyID)
}

// SetClientKeyStatus never generates or reads a secret and never changes a Job.
// The store serializes the version check and audit with the status transition.
func (manager *ClientKeyConfigManagerImpl) SetClientKeyStatus(ctx context.Context, request ClientKeyStatusUpdate) (ClientKeyRecord, error) {
	if manager == nil || manager.store == nil {
		return ClientKeyRecord{}, ErrClientKeyConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return ClientKeyRecord{}, err
	}
	var err error
	request.TenantID, err = normalizeRawID(request.TenantID, IDTenant)
	if err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: Tenant ID is invalid", ErrInvalidArgument)
	}
	request.ClientKeyID, err = normalizeRawID(request.ClientKeyID, IDClientKey)
	if err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: Client Key ID is invalid", ErrInvalidArgument)
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return ClientKeyRecord{}, fmt.Errorf("%w: Client Key status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	if request.ExpectedVersion < 1 {
		return ClientKeyRecord{}, fmt.Errorf("%w: expected_version must be positive", ErrInvalidArgument)
	}
	// Audit metadata follows the same bounded rules as template lifecycle writes.
	if err := validateTemplateActor(request.Actor); err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	return manager.store.SetClientKeyStatus(ctx, request)
}

// DeleteClientKey retires the key without deleting the row referenced by
// accepted Jobs. The store applies deletion and admission shutdown atomically.
func (manager *ClientKeyConfigManagerImpl) DeleteClientKey(ctx context.Context, request ClientKeyDelete) error {
	if manager == nil || manager.store == nil {
		return ErrClientKeyConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var err error
	request.TenantID, err = normalizeRawID(request.TenantID, IDTenant)
	if err != nil {
		return fmt.Errorf("%w: Tenant ID is invalid", ErrInvalidArgument)
	}
	request.ClientKeyID, err = normalizeRawID(request.ClientKeyID, IDClientKey)
	if err != nil {
		return fmt.Errorf("%w: Client Key ID is invalid", ErrInvalidArgument)
	}
	if request.ExpectedVersion < 1 {
		return fmt.Errorf("%w: expected_version must be positive", ErrInvalidArgument)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	return manager.store.DeleteClientKey(ctx, request)
}

func (manager *ClientKeyConfigManagerImpl) SetClientKeyPolicy(ctx context.Context, request ClientKeyPolicyUpdate) (ClientKeyRecord, error) {
	if manager == nil || manager.store == nil {
		return ClientKeyRecord{}, ErrClientKeyConfigUnavailable
	}
	if err := ctx.Err(); err != nil {
		return ClientKeyRecord{}, err
	}
	var err error
	request.TenantID, err = normalizeRawID(request.TenantID, IDTenant)
	if err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: Tenant ID is invalid", ErrInvalidArgument)
	}
	request.ClientKeyID, err = normalizeRawID(request.ClientKeyID, IDClientKey)
	if err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: Client Key ID is invalid", ErrInvalidArgument)
	}
	request.ProtocolMode, request.AllowedProtocols, err = intake.NormalizeProtocolPolicy(request.ProtocolMode, request.AllowedProtocols)
	if err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	if err := manager.validateProtocols(ctx, request.ProtocolMode, request.AllowedProtocols); err != nil {
		return ClientKeyRecord{}, err
	}
	if request.ExpectedVersion < 1 {
		return ClientKeyRecord{}, fmt.Errorf("%w: expected_version must be positive", ErrInvalidArgument)
	}
	// Audit metadata follows the same bounded rules as template lifecycle writes.
	if err := validateTemplateActor(request.Actor); err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ClientKeyRecord{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	request.AllowedPublicModelIDs, err = normalizeClientKeyModelGrants(request.AllowedPublicModelIDs)
	if err != nil {
		return ClientKeyRecord{}, err
	}

	store, ok := manager.store.(ClientKeyPolicyStore)
	if !ok {
		return ClientKeyRecord{}, ErrClientKeyConfigUnavailable
	}
	return store.SetClientKeyPolicy(ctx, request)
}

func normalizeClientKeyCreate(request ClientKeyCreate) (ClientKeyCreate, []string, error) {
	var policyErr error
	request.ProtocolMode, request.AllowedProtocols, policyErr = intake.NormalizeProtocolPolicy(request.ProtocolMode, request.AllowedProtocols)
	if policyErr != nil {
		return ClientKeyCreate{}, nil, fmt.Errorf("%w: %w", ErrInvalidArgument, policyErr)
	}
	request.TenantID = strings.TrimSpace(request.TenantID)
	request.Status = strings.ToUpper(strings.TrimSpace(request.Status))

	if request.Status == "" {
		request.Status = "ACTIVE"
	}
	if request.Status != "ACTIVE" && request.Status != "DISABLED" {
		return ClientKeyCreate{}, nil, fmt.Errorf("%w: Client Key status must be ACTIVE or DISABLED", ErrInvalidArgument)
	}
	if request.TenantID == "" {
		return ClientKeyCreate{}, nil, fmt.Errorf("%w: Tenant ID is required", ErrInvalidArgument)
	}
	modelIDs, err := normalizeClientKeyModelGrants(request.AllowedPublicModelIDs)
	if err != nil {
		return ClientKeyCreate{}, nil, err
	}
	request.AllowedPublicModelIDs = modelIDs
	return request, modelIDs, nil
}

func normalizeClientKeyModelGrants(publicIDs []string) ([]string, error) {
	if len(publicIDs) == 0 {
		return nil, fmt.Errorf("%w: at least one allowed Public Model is required", ErrInvalidArgument)
	}
	modelIDs := make([]string, 0, len(publicIDs))
	seen := make(map[string]struct{}, len(publicIDs))
	for _, publicID := range publicIDs {
		publicID = strings.TrimSpace(publicID)
		rawID, err := normalizeRawID(publicID, IDPublicModel)
		if err != nil {
			return nil, fmt.Errorf("%w: allowed_public_model_ids contains an invalid Public Model ID", ErrInvalidArgument)
		}
		if _, exists := seen[rawID]; exists {
			continue
		}
		seen[rawID] = struct{}{}
		modelIDs = append(modelIDs, rawID)
	}
	return modelIDs, nil
}

// normalizeRawID accepts either the public operator form (pm_<ULID>) or the
// already-decoded database form used by other control-plane boundaries.
func normalizeRawID(value string, kind IDKind) (string, error) {
	if strings.HasPrefix(value, string(kind)+"_") {
		return DecodeID(value, kind)
	}
	encoded, err := EncodeID(value, kind)
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(encoded, string(kind)+"_"), nil
}

var _ ClientKeyConfigManager = (*ClientKeyConfigManagerImpl)(nil)
