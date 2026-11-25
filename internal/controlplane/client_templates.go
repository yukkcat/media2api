package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

// Client Protocol Template lifecycle values are intentionally separate from
// Provider Protocol Template types. The two catalogs have different trust
// relationships and are consumed by different runtime seams.
const (
	ClientProtocolTemplateDraftStatus       = "DRAFT"
	ClientProtocolTemplatePublishedStatus   = "PUBLISHED"
	ClientProtocolTemplateRetiredStatus     = "RETIRED"
	ClientProtocolTemplateAuditDraftCreated = "DRAFT_CREATED"
	ClientProtocolTemplateAuditDraftUpdated = "DRAFT_UPDATED"
	ClientProtocolTemplateAuditPublished    = "PUBLISHED"
	ClientProtocolTemplateAuditRetired      = "RETIRED"
)

var (
	ErrClientProtocolTemplateNotFound        = errors.New("client protocol template was not found")
	ErrClientProtocolTemplateConflict        = errors.New("client protocol template conflicts with an existing revision")
	ErrClientProtocolTemplateVersionConflict = errors.New("client protocol template draft version conflicts with the stored version")
	ErrClientProtocolTemplateStateConflict   = errors.New("client protocol template is not in the requested state")
)

// ClientProtocolTemplateValidation is the canonical, safe-to-persist result
// of compiling one caller-facing Client Protocol Template. Definition is the
// normalized JSON emitted by the bounded custom Client Template compiler.
type ClientProtocolTemplateValidation struct {
	Revision        string
	Protocol        string
	AdapterRevision string
	Definition      []byte
	Checksum        []byte
}

// ValidateClientProtocolTemplate compiles a caller-facing definition without
// touching PostgreSQL or performing provider I/O. It is the single validation
// entry point used before a draft is created and again before publication.
func ValidateClientProtocolTemplate(raw []byte) (ClientProtocolTemplateValidation, error) {
	compiled, err := customin.CompileJSON(raw)
	if err != nil {
		return ClientProtocolTemplateValidation{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		return ClientProtocolTemplateValidation{}, fmt.Errorf("encode normalized Client Protocol Template: %w", err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		return ClientProtocolTemplateValidation{}, fmt.Errorf("checksum normalized Client Protocol Template: %w", err)
	}
	return ClientProtocolTemplateValidation{
		Revision:        compiled.Revision(),
		Protocol:        customin.Protocol,
		AdapterRevision: customin.AdapterRevision,
		Definition:      append([]byte(nil), definition...),
		Checksum:        append([]byte(nil), checksum[:]...),
	}, nil
}

type ClientProtocolTemplateDraft struct {
	Revision        string
	Protocol        string
	AdapterRevision string
	Definition      []byte
	Checksum        []byte
	Status          string
	Version         int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
	PublishedAt     *time.Time
}

type ClientProtocolTemplateRevision struct {
	Revision        string
	Protocol        string
	AdapterRevision string
	Definition      []byte
	Checksum        []byte
	Status          string
	CreatedAt       time.Time
	PublishedAt     time.Time
	RetiredAt       *time.Time
}

type CreateClientProtocolTemplateDraftRequest struct {
	Definition []byte
	Actor      string
	Reason     string
}

type UpdateClientProtocolTemplateDraftRequest struct {
	Revision        string
	Definition      []byte
	ExpectedVersion int64
	Actor           string
	Reason          string
}

type PublishClientProtocolTemplateRequest struct {
	ExpectedVersion int64 // Zero preserves older API callers; console publication always supplies a version.
	Revision        string
	Actor           string
	Reason          string
}

type RetireClientProtocolTemplateRequest struct {
	Revision string
	Actor    string
	Reason   string
}

// ClientProtocolTemplateStore is the durable control-plane seam. Each
// implementation must commit its state transition and audit event atomically.
type ClientProtocolTemplateStore interface {
	CreateClientProtocolTemplateDraft(context.Context, ClientProtocolTemplateValidation, string, string) (ClientProtocolTemplateDraft, error)
	UpdateClientProtocolTemplateDraft(context.Context, string, ClientProtocolTemplateValidation, int64, string, string) (ClientProtocolTemplateDraft, error)
	PublishClientProtocolTemplateDraft(context.Context, string, string, string, int64) (ClientProtocolTemplateRevision, error)
	RetireClientProtocolTemplate(context.Context, string, string, string) (ClientProtocolTemplateRevision, error)
}

// ClientProtocolTemplateManager owns pure request validation and delegates
// durable state transitions to a store. HTTP, CLI, and future automation can
// therefore share the same invariants without depending on PostgreSQL.
type ClientProtocolTemplateManager struct {
	store ClientProtocolTemplateStore
}

func NewClientProtocolTemplateManager(store ClientProtocolTemplateStore) (*ClientProtocolTemplateManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Client Protocol Template Store is required")
	}
	return &ClientProtocolTemplateManager{store: store}, nil
}

func (manager *ClientProtocolTemplateManager) Validate(raw []byte) (ClientProtocolTemplateValidation, error) {
	return ValidateClientProtocolTemplate(raw)
}

func (manager *ClientProtocolTemplateManager) CreateDraft(ctx context.Context, request CreateClientProtocolTemplateDraftRequest) (ClientProtocolTemplateDraft, error) {
	if manager == nil || manager.store == nil {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("Client Protocol Template Manager is not configured")
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	validated, err := ValidateClientProtocolTemplate(request.Definition)
	if err != nil {
		return ClientProtocolTemplateDraft{}, err
	}
	return manager.store.CreateClientProtocolTemplateDraft(ctx, validated, request.Actor, request.Reason)
}

func (manager *ClientProtocolTemplateManager) UpdateDraft(ctx context.Context, request UpdateClientProtocolTemplateDraftRequest) (ClientProtocolTemplateDraft, error) {
	if manager == nil || manager.store == nil {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("Client Protocol Template Manager is not configured")
	}
	revision := strings.TrimSpace(request.Revision)
	if revision == "" || revision != request.Revision || !validClientProtocolTemplateRevision(revision) {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: revision must be a safe, trimmed, non-empty value", ErrInvalidArgument)
	}
	if request.ExpectedVersion < 1 {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: expected draft version must be positive", ErrInvalidArgument)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	validated, err := ValidateClientProtocolTemplate(request.Definition)
	if err != nil {
		return ClientProtocolTemplateDraft{}, err
	}
	if validated.Revision != revision {
		return ClientProtocolTemplateDraft{}, fmt.Errorf("%w: definition revision %q does not match requested revision %q", ErrInvalidArgument, validated.Revision, revision)
	}
	return manager.store.UpdateClientProtocolTemplateDraft(ctx, revision, validated, request.ExpectedVersion, request.Actor, request.Reason)
}

func (manager *ClientProtocolTemplateManager) Publish(ctx context.Context, request PublishClientProtocolTemplateRequest) (ClientProtocolTemplateRevision, error) {
	if manager == nil || manager.store == nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("Client Protocol Template Manager is not configured")
	}
	if err := validateClientProtocolTemplateRevision(request.Revision); err != nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: revision: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	if request.ExpectedVersion < 0 {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: expected version must not be negative", ErrInvalidArgument)
	}
	return manager.store.PublishClientProtocolTemplateDraft(ctx, request.Revision, request.Actor, request.Reason, request.ExpectedVersion)
}

func (manager *ClientProtocolTemplateManager) Retire(ctx context.Context, request RetireClientProtocolTemplateRequest) (ClientProtocolTemplateRevision, error) {
	if manager == nil || manager.store == nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("Client Protocol Template Manager is not configured")
	}
	if err := validateClientProtocolTemplateRevision(request.Revision); err != nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: revision: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ClientProtocolTemplateRevision{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	return manager.store.RetireClientProtocolTemplate(ctx, request.Revision, request.Actor, request.Reason)
}

func validateClientProtocolTemplateRevision(revision string) error {
	if revision == "" || revision != strings.TrimSpace(revision) || !validClientProtocolTemplateRevision(revision) {
		return fmt.Errorf("revision must be a safe, trimmed value of at most 128 bytes")
	}
	return nil
}

func validClientProtocolTemplateRevision(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	first := value[0]
	if (first < 'a' || first > 'z') && (first < 'A' || first > 'Z') && (first < '0' || first > '9') {
		return false
	}
	for index := range []byte(value) {
		current := value[index]
		if current >= 'a' && current <= 'z' || current >= 'A' && current <= 'Z' || current >= '0' && current <= '9' || current == '.' || current == '_' || current == '-' || current == '~' {
			continue
		}
		return false
	}
	return true
}

var _ ClientProtocolTemplateStore = clientProtocolTemplateNilStore{}

type clientProtocolTemplateNilStore struct{}

func (clientProtocolTemplateNilStore) CreateClientProtocolTemplateDraft(context.Context, ClientProtocolTemplateValidation, string, string) (ClientProtocolTemplateDraft, error) {
	return ClientProtocolTemplateDraft{}, errors.New("nil Client Protocol Template store")
}

func (clientProtocolTemplateNilStore) UpdateClientProtocolTemplateDraft(context.Context, string, ClientProtocolTemplateValidation, int64, string, string) (ClientProtocolTemplateDraft, error) {
	return ClientProtocolTemplateDraft{}, errors.New("nil Client Protocol Template store")
}

func (clientProtocolTemplateNilStore) PublishClientProtocolTemplateDraft(context.Context, string, string, string, int64) (ClientProtocolTemplateRevision, error) {
	return ClientProtocolTemplateRevision{}, errors.New("nil Client Protocol Template store")
}

func (clientProtocolTemplateNilStore) RetireClientProtocolTemplate(context.Context, string, string, string) (ClientProtocolTemplateRevision, error) {
	return ClientProtocolTemplateRevision{}, errors.New("nil Client Protocol Template store")
}
