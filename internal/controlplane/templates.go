package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
)

const (
	ProtocolTemplateDraftStatus       = "DRAFT"
	ProtocolTemplatePublishedStatus   = "PUBLISHED"
	ProtocolTemplateRetiredStatus     = "RETIRED"
	ProtocolTemplateAuditDraftCreated = "DRAFT_CREATED"
	ProtocolTemplateAuditDraftUpdated = "DRAFT_UPDATED"
	ProtocolTemplateAuditPublished    = "PUBLISHED"
	ProtocolTemplateAuditRetired      = "RETIRED"
)

var (
	ErrTemplateNotFound        = errors.New("protocol template was not found")
	ErrTemplateConflict        = errors.New("protocol template conflicts with an existing revision")
	ErrTemplateVersionConflict = errors.New("protocol template draft version conflicts with the stored version")
	ErrTemplateStateConflict   = errors.New("protocol template is not in the requested state")
)

// ProtocolTemplateValidation is the canonical, safe-to-persist result of
// compiling one declarative Provider Protocol Template. Definition is the
// normalized JSON emitted by the compiler, never the caller's original bytes.
type ProtocolTemplateValidation struct {
	Revision        string
	Protocol        string
	AdapterRevision string
	Definition      []byte
	Checksum        []byte
}

// ValidateProtocolTemplate compiles a template without touching PostgreSQL or
// a provider. It is the single validation entry point used before a draft is
// created and again by the PostgreSQL store before publication.
func ValidateProtocolTemplate(raw []byte) (ProtocolTemplateValidation, error) {
	compiled, err := providertemplate.CompileJSON(raw)
	if err != nil {
		return ProtocolTemplateValidation{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		return ProtocolTemplateValidation{}, fmt.Errorf("encode normalized Protocol Template: %w", err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		return ProtocolTemplateValidation{}, fmt.Errorf("checksum normalized Protocol Template: %w", err)
	}
	return ProtocolTemplateValidation{
		Revision:        compiled.Revision(),
		Protocol:        compiled.Definition().Protocol,
		AdapterRevision: providertemplate.AdapterRevision,
		Definition:      append([]byte(nil), definition...),
		Checksum:        append([]byte(nil), checksum[:]...),
	}, nil
}

type ProtocolTemplateDraft struct {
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

type ProtocolTemplateRevision struct {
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

type CreateProtocolTemplateDraftRequest struct {
	Definition []byte
	Actor      string
	Reason     string
}

type UpdateProtocolTemplateDraftRequest struct {
	Revision        string
	Definition      []byte
	ExpectedVersion int64
	Actor           string
	Reason          string
}

type PublishProtocolTemplateRequest struct {
	ExpectedVersion int64 // Zero preserves older API callers; console publication always supplies a version.
	Revision        string
	Actor           string
	Reason          string
}

type RetireProtocolTemplateRequest struct {
	Revision string
	Actor    string
	Reason   string
}

// ProtocolTemplateStore is the durable control-plane seam. Implementations
// must commit the state transition and its audit event atomically.
type ProtocolTemplateStore interface {
	CreateProtocolTemplateDraft(context.Context, ProtocolTemplateValidation, string, string) (ProtocolTemplateDraft, error)
	UpdateProtocolTemplateDraft(context.Context, string, ProtocolTemplateValidation, int64, string, string) (ProtocolTemplateDraft, error)
	PublishProtocolTemplateDraft(context.Context, string, string, string, int64) (ProtocolTemplateRevision, error)
	RetireProtocolTemplate(context.Context, string, string, string) (ProtocolTemplateRevision, error)
}

// ProtocolTemplateManager owns pure request validation and delegates durable
// state transitions to a transactional store. Keeping this layer independent
// of PostgreSQL makes HTTP, CLI, and future automation use the same rules.
type ProtocolTemplateManager struct {
	store ProtocolTemplateStore
}

func NewProtocolTemplateManager(store ProtocolTemplateStore) (*ProtocolTemplateManager, error) {
	if store == nil {
		return nil, fmt.Errorf("Protocol Template Store is required")
	}
	return &ProtocolTemplateManager{store: store}, nil
}

func (manager *ProtocolTemplateManager) Validate(raw []byte) (ProtocolTemplateValidation, error) {
	return ValidateProtocolTemplate(raw)
}

func (manager *ProtocolTemplateManager) CreateDraft(ctx context.Context, request CreateProtocolTemplateDraftRequest) (ProtocolTemplateDraft, error) {
	if manager == nil || manager.store == nil {
		return ProtocolTemplateDraft{}, fmt.Errorf("Protocol Template Manager is not configured")
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	validated, err := ValidateProtocolTemplate(request.Definition)
	if err != nil {
		return ProtocolTemplateDraft{}, err
	}
	return manager.store.CreateProtocolTemplateDraft(ctx, validated, request.Actor, request.Reason)
}

func (manager *ProtocolTemplateManager) UpdateDraft(ctx context.Context, request UpdateProtocolTemplateDraftRequest) (ProtocolTemplateDraft, error) {
	if manager == nil || manager.store == nil {
		return ProtocolTemplateDraft{}, fmt.Errorf("Protocol Template Manager is not configured")
	}
	revision := strings.TrimSpace(request.Revision)
	if revision == "" || revision != request.Revision {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: revision must be trimmed and non-empty", ErrInvalidArgument)
	}
	if request.ExpectedVersion < 1 {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: expected draft version must be positive", ErrInvalidArgument)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	validated, err := ValidateProtocolTemplate(request.Definition)
	if err != nil {
		return ProtocolTemplateDraft{}, err
	}
	if validated.Revision != revision {
		return ProtocolTemplateDraft{}, fmt.Errorf("%w: definition revision %q does not match requested revision %q", ErrInvalidArgument, validated.Revision, revision)
	}
	return manager.store.UpdateProtocolTemplateDraft(ctx, revision, validated, request.ExpectedVersion, request.Actor, request.Reason)
}

func (manager *ProtocolTemplateManager) Publish(ctx context.Context, request PublishProtocolTemplateRequest) (ProtocolTemplateRevision, error) {
	if manager == nil || manager.store == nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("Protocol Template Manager is not configured")
	}
	if err := validateTemplateRevision(request.Revision); err != nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: revision: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	if request.ExpectedVersion < 0 {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: expected version must not be negative", ErrInvalidArgument)
	}
	return manager.store.PublishProtocolTemplateDraft(ctx, request.Revision, request.Actor, request.Reason, request.ExpectedVersion)
}

func (manager *ProtocolTemplateManager) Retire(ctx context.Context, request RetireProtocolTemplateRequest) (ProtocolTemplateRevision, error) {
	if manager == nil || manager.store == nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("Protocol Template Manager is not configured")
	}
	if err := validateTemplateRevision(request.Revision); err != nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: revision: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateActor(request.Actor); err != nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: actor: %w", ErrInvalidArgument, err)
	}
	if err := validateTemplateReason(request.Reason); err != nil {
		return ProtocolTemplateRevision{}, fmt.Errorf("%w: reason: %w", ErrInvalidArgument, err)
	}
	return manager.store.RetireProtocolTemplate(ctx, request.Revision, request.Actor, request.Reason)
}

func validateTemplateRevision(revision string) error {
	if revision == "" || revision != strings.TrimSpace(revision) || len(revision) > 128 {
		return fmt.Errorf("revision must contain between 1 and 128 trimmed bytes")
	}
	for _, character := range revision {
		if unicode.IsControl(character) {
			return fmt.Errorf("revision cannot contain control characters")
		}
	}
	return nil
}

func validateTemplateActor(actor string) error {
	if actor == "" || actor != strings.TrimSpace(actor) || len(actor) > 128 {
		return fmt.Errorf("actor must contain between 1 and 128 trimmed bytes")
	}
	for _, character := range actor {
		if unicode.IsControl(character) {
			return fmt.Errorf("actor cannot contain control characters")
		}
	}
	return nil
}

func validateTemplateReason(reason string) error {
	if len(reason) > 1024 || reason != strings.TrimSpace(reason) {
		return fmt.Errorf("reason must be at most 1024 trimmed bytes")
	}
	for _, character := range reason {
		if unicode.IsControl(character) {
			return fmt.Errorf("reason cannot contain control characters")
		}
	}
	return nil
}

var _ ProtocolTemplateStore = nilStore{}

// nilStore exists only to make accidental interface drift a compile-time
// failure without coupling this domain package to a concrete database.
type nilStore struct{}

func (nilStore) CreateProtocolTemplateDraft(context.Context, ProtocolTemplateValidation, string, string) (ProtocolTemplateDraft, error) {
	return ProtocolTemplateDraft{}, errors.New("nil template store")
}
func (nilStore) UpdateProtocolTemplateDraft(context.Context, string, ProtocolTemplateValidation, int64, string, string) (ProtocolTemplateDraft, error) {
	return ProtocolTemplateDraft{}, errors.New("nil template store")
}
func (nilStore) PublishProtocolTemplateDraft(context.Context, string, string, string, int64) (ProtocolTemplateRevision, error) {
	return ProtocolTemplateRevision{}, errors.New("nil template store")
}
func (nilStore) RetireProtocolTemplate(context.Context, string, string, string) (ProtocolTemplateRevision, error) {
	return ProtocolTemplateRevision{}, errors.New("nil template store")
}
