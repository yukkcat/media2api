// Package custom implements the caller-facing, bounded JSON Client Protocol
// Template. A Client Template only describes how a request document maps to
// the canonical image request and how a durable Job is rendered back. It does
// not execute code, perform network I/O, or own the execution lifecycle.
package custom

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

const (
	maxDefinitionBytes = 1 << 20
	maxRevisionBytes   = 128
	// Protocol and AdapterRevision are persisted alongside custom Client
	// Template definitions so the runtime catalog cannot accidentally load a
	// Provider Template with the same revision identity.
	Protocol        = "CUSTOM_CLIENT"
	AdapterRevision = "custom-client-json/v1"
)

// Mode controls the completion contract exposed by a Client Template. The
// underlying Job is always durable and asynchronous; Sync only adds a bounded
// presentation wait before falling back to the pending response.
type Mode string

const (
	ModeAsync Mode = "async"
	ModeSync  Mode = "sync"
)

func (mode Mode) Valid() bool {
	return mode == ModeAsync || mode == ModeSync
}

// Projection is the Artifact representation needed by a response template.
// Auto derives the least surprising projection from the references used by
// the compiled response templates.
type Projection string

const (
	ProjectionMetadata Projection = "metadata"
	ProjectionURL      Projection = "url"
	ProjectionBase64   Projection = "base64"
	ProjectionAuto     Projection = "auto"
)

func (projection Projection) Valid() bool {
	switch projection {
	case ProjectionMetadata, ProjectionURL, ProjectionBase64, ProjectionAuto:
		return true
	default:
		return false
	}
}

// Phase identifies the durable response state being rendered.
type Phase string

const (
	PhaseAccepted  Phase = "accepted"
	PhasePending   Phase = "pending"
	PhaseSucceeded Phase = "succeeded"
	PhaseFailed    Phase = "failed"
	PhaseCanceled  Phase = "canceled"
)

// Definition is the versioned JSON document stored or supplied by an
// operator. Paths use either dotted notation (for example
// "input.prompt" or "images[0].artifact_id") or RFC 6901 JSON Pointer
// notation (for example "/input/prompt").
//
// V1 deliberately accepts image requests only. Video will reuse this runtime
// after the canonical video capability and artifact rules are introduced.
type Definition struct {
	Revision string          `json:"revision"`
	Mode     Mode            `json:"mode"`
	Request  RequestMapping  `json:"request"`
	Response ResponseMapping `json:"response"`
}

// RequestMapping maps a custom JSON request into media.Request. Kind and
// Operation are constants in the template so a caller cannot change the
// execution class by changing a request field.
type RequestMapping struct {
	ImageContract       json.RawMessage `json:"image_contract,omitempty"`
	Kind                media.Kind      `json:"kind"`
	Operation           media.Operation `json:"operation"`
	ModelPath           string          `json:"model_path"`
	PromptPath          string          `json:"prompt_path,omitempty"`
	NegativePromptPath  string          `json:"negative_prompt_path,omitempty"`
	InputsPath          string          `json:"inputs_path,omitempty"`
	MaskPath            string          `json:"mask_path,omitempty"`
	CountPath           string          `json:"count_path,omitempty"`
	WidthPath           string          `json:"width_path,omitempty"`
	HeightPath          string          `json:"height_path,omitempty"`
	AspectRatioPath     string          `json:"aspect_ratio_path,omitempty"`
	QualityPath         string          `json:"quality_path,omitempty"`
	DurationPath        string          `json:"duration_seconds_path,omitempty"`
	DeliveryPath        string          `json:"delivery_path,omitempty"`
	WebhookPath         string          `json:"webhook_path,omitempty"`
	MetadataPath        string          `json:"metadata_path,omitempty"`
	ProviderOptionsPath string          `json:"provider_options_path,omitempty"`
}

// ResponseMapping contains one JSON response body for each durable phase.
// Every phase is required, even when a deployment does not normally expose
// it, so retries and terminal state reads cannot silently change shape.
type ResponseMapping struct {
	Projection Projection      `json:"projection,omitempty"`
	Accepted   json.RawMessage `json:"accepted"`
	Pending    json.RawMessage `json:"pending"`
	Succeeded  json.RawMessage `json:"succeeded"`
	Failed     json.RawMessage `json:"failed"`
	Canceled   json.RawMessage `json:"canceled"`

	AcceptedStatus  int `json:"accepted_status,omitempty"`
	PendingStatus   int `json:"pending_status,omitempty"`
	SucceededStatus int `json:"succeeded_status,omitempty"`
	FailedStatus    int `json:"failed_status,omitempty"`
	CanceledStatus  int `json:"canceled_status,omitempty"`
}

var (
	ErrInvalidDefinition = errors.New("custom Client Template definition is invalid")
	ErrTemplateNotFound  = errors.New("custom Client Template was not found")
)

// Template is an immutable, validated runtime definition.
type Template struct {
	definition   Definition
	imageRequest *valueNode
	responses    map[Phase]*valueNode
	projection   Projection
}

// CompileJSON decodes and validates one complete definition. The size check
// happens before decoding so an oversized document cannot consume unbounded
// parser memory.
func CompileJSON(raw []byte) (*Template, error) {
	if len(raw) == 0 || len(raw) > maxDefinitionBytes {
		return nil, fmt.Errorf("%w: definition must be between 1 and %d bytes", ErrInvalidDefinition, maxDefinitionBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var definition Definition
	if err := decoder.Decode(&definition); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("%w: definition contains trailing JSON", ErrInvalidDefinition)
	}
	return Compile(definition)
}

// Compile normalizes and validates a definition, then copies all mutable
// values into an immutable runtime form.
func Compile(definition Definition) (*Template, error) {
	definition = normalizeDefinition(definition)
	if err := validateDefinition(definition); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	imageRequest, err := compileImageRequest(definition.Request)
	if err != nil {
		return nil, fmt.Errorf("%w: image request: %w", ErrInvalidDefinition, err)
	}
	responses := map[Phase]json.RawMessage{
		PhaseAccepted:  definition.Response.Accepted,
		PhasePending:   definition.Response.Pending,
		PhaseSucceeded: definition.Response.Succeeded,
		PhaseFailed:    definition.Response.Failed,
		PhaseCanceled:  definition.Response.Canceled,
	}
	compiled := make(map[Phase]*valueNode, len(responses))
	for phase, raw := range responses {
		node, err := compileValue(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: response %s: %w", ErrInvalidDefinition, phase, err)
		}
		if err := validateNodeReferences(node, false); err != nil {
			return nil, fmt.Errorf("%w: response %s: %w", ErrInvalidDefinition, phase, err)
		}
		compiled[phase] = node
	}
	projection, err := resolveProjection(definition.Response.Projection, compiled)
	if err != nil {
		return nil, fmt.Errorf("%w: response projection: %w", ErrInvalidDefinition, err)
	}
	return &Template{definition: cloneDefinition(definition), imageRequest: imageRequest, responses: compiled, projection: projection}, nil
}

func normalizeDefinition(definition Definition) Definition {
	definition.Request.ImageContract = normalizeRaw(definition.Request.ImageContract)
	definition.Revision = strings.TrimSpace(definition.Revision)
	definition.Mode = Mode(strings.ToLower(strings.TrimSpace(string(definition.Mode))))
	definition.Request.Kind = media.Kind(strings.ToLower(strings.TrimSpace(string(definition.Request.Kind))))
	definition.Request.Operation = media.Operation(strings.ToLower(strings.TrimSpace(string(definition.Request.Operation))))
	definition.Request.ModelPath = strings.TrimSpace(definition.Request.ModelPath)
	definition.Request.PromptPath = strings.TrimSpace(definition.Request.PromptPath)
	definition.Request.NegativePromptPath = strings.TrimSpace(definition.Request.NegativePromptPath)
	definition.Request.InputsPath = strings.TrimSpace(definition.Request.InputsPath)
	definition.Request.MaskPath = strings.TrimSpace(definition.Request.MaskPath)
	definition.Request.CountPath = strings.TrimSpace(definition.Request.CountPath)
	definition.Request.WidthPath = strings.TrimSpace(definition.Request.WidthPath)
	definition.Request.HeightPath = strings.TrimSpace(definition.Request.HeightPath)
	definition.Request.AspectRatioPath = strings.TrimSpace(definition.Request.AspectRatioPath)
	definition.Request.QualityPath = strings.TrimSpace(definition.Request.QualityPath)
	definition.Request.DurationPath = strings.TrimSpace(definition.Request.DurationPath)
	definition.Request.DeliveryPath = strings.TrimSpace(definition.Request.DeliveryPath)
	definition.Request.WebhookPath = strings.TrimSpace(definition.Request.WebhookPath)
	definition.Request.MetadataPath = strings.TrimSpace(definition.Request.MetadataPath)
	definition.Request.ProviderOptionsPath = strings.TrimSpace(definition.Request.ProviderOptionsPath)
	definition.Response.Projection = Projection(strings.ToLower(strings.TrimSpace(string(definition.Response.Projection))))
	definition.Response.Accepted = normalizeRaw(definition.Response.Accepted)
	definition.Response.Pending = normalizeRaw(definition.Response.Pending)
	definition.Response.Succeeded = normalizeRaw(definition.Response.Succeeded)
	definition.Response.Failed = normalizeRaw(definition.Response.Failed)
	definition.Response.Canceled = normalizeRaw(definition.Response.Canceled)
	return definition
}

func validateDefinition(definition Definition) error {
	if definition.Revision == "" || len(definition.Revision) > maxRevisionBytes || !validRevision(definition.Revision) {
		return fmt.Errorf("revision must be a single safe path segment of at most %d bytes", maxRevisionBytes)
	}
	if !definition.Mode.Valid() {
		return fmt.Errorf("mode must be async or sync")
	}
	if definition.Request.Kind != media.KindImage {
		return fmt.Errorf("only image Client Templates are enabled in V1")
	}
	if !definition.Request.Operation.Valid() {
		return fmt.Errorf("request operation %q is invalid", definition.Request.Operation)
	}
	paths := map[string]string{
		"model_path":            definition.Request.ModelPath,
		"prompt_path":           definition.Request.PromptPath,
		"negative_prompt_path":  definition.Request.NegativePromptPath,
		"inputs_path":           definition.Request.InputsPath,
		"mask_path":             definition.Request.MaskPath,
		"count_path":            definition.Request.CountPath,
		"width_path":            definition.Request.WidthPath,
		"height_path":           definition.Request.HeightPath,
		"aspect_ratio_path":     definition.Request.AspectRatioPath,
		"quality_path":          definition.Request.QualityPath,
		"duration_seconds_path": definition.Request.DurationPath,
		"delivery_path":         definition.Request.DeliveryPath,
		"webhook_path":          definition.Request.WebhookPath,
		"metadata_path":         definition.Request.MetadataPath,
		"provider_options_path": definition.Request.ProviderOptionsPath,
	}
	for name, path := range paths {
		if len(definition.Request.ImageContract) > 0 && name != "delivery_path" && name != "webhook_path" && name != "metadata_path" {
			if path != "" {
				return fmt.Errorf("image_contract cannot be combined with %s", name)
			}
			continue
		}
		if path == "" && name != "model_path" {
			continue
		}
		if err := validatePath(path); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if !definition.Response.Projection.Valid() && definition.Response.Projection != "" {
		return fmt.Errorf("response projection %q is invalid", definition.Response.Projection)
	}
	for name, body := range map[string]json.RawMessage{
		"accepted":  definition.Response.Accepted,
		"pending":   definition.Response.Pending,
		"succeeded": definition.Response.Succeeded,
		"failed":    definition.Response.Failed,
		"canceled":  definition.Response.Canceled,
	} {
		if len(bytes.TrimSpace(body)) == 0 {
			return fmt.Errorf("response %s body is required", name)
		}
		if !json.Valid(body) {
			return fmt.Errorf("response %s body is invalid JSON", name)
		}
	}
	statuses := map[string]int{
		"accepted_status":  definition.Response.AcceptedStatus,
		"pending_status":   definition.Response.PendingStatus,
		"succeeded_status": definition.Response.SucceededStatus,
		"failed_status":    definition.Response.FailedStatus,
		"canceled_status":  definition.Response.CanceledStatus,
	}
	for name, status := range statuses {
		if status != 0 && (status < 200 || status > 599) {
			return fmt.Errorf("%s must be between 200 and 599", name)
		}
	}
	return nil
}

func validRevision(value string) bool {
	if value == "" {
		return false
	}
	first := value[0]
	if (first < 'a' || first > 'z') && (first < 'A' || first > 'Z') && (first < '0' || first > '9') {
		return false
	}
	for index, current := range []byte(value) {
		if current >= 'a' && current <= 'z' || current >= 'A' && current <= 'Z' || current >= '0' && current <= '9' || current == '.' || current == '_' || current == '-' || current == '~' {
			continue
		}
		if index == 0 || current == '/' || current == '\\' || current == ':' || current == '%' || current <= 0x20 {
			return false
		}
		return false
	}
	return true
}

func cloneDefinition(source Definition) Definition {
	clone := source
	clone.Request.ImageContract = cloneRaw(source.Request.ImageContract)
	clone.Response.Accepted = cloneRaw(source.Response.Accepted)
	clone.Response.Pending = cloneRaw(source.Response.Pending)
	clone.Response.Succeeded = cloneRaw(source.Response.Succeeded)
	clone.Response.Failed = cloneRaw(source.Response.Failed)
	clone.Response.Canceled = cloneRaw(source.Response.Canceled)
	return clone
}

func cloneRaw(source json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), source...)
}

func normalizeRaw(source json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(source)
	if len(trimmed) == 0 {
		return nil
	}
	// JSONB may reorder nested keys between draft creation and publication.
	// Marshal parsed objects in a stable order without rounding JSON numbers.
	value, err := decodeJSONValue(trimmed)
	if err != nil {
		return cloneRaw(trimmed)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return cloneRaw(trimmed)
	}
	return encoded
}

// Definition returns a defensive copy suitable for persistence or display.
func (template *Template) Definition() Definition {
	if template == nil {
		return Definition{}
	}
	return cloneDefinition(template.definition)
}

// DefinitionJSON returns the normalized, deterministic representation used by
// the Client Template catalog checksum. It is deliberately separate from the
// runtime evaluator so a database row can be verified before registration.
func (template *Template) DefinitionJSON() ([]byte, error) {
	if template == nil {
		return nil, errors.New("Client Template is nil")
	}
	payload, err := json.Marshal(template.Definition())
	if err != nil {
		return nil, fmt.Errorf("encode Client Template definition: %w", err)
	}
	return payload, nil
}

// Checksum returns the SHA-256 identity of DefinitionJSON. It is a
// configuration integrity check, not a credential or authorization token.
func (template *Template) Checksum() ([sha256.Size]byte, error) {
	payload, err := template.DefinitionJSON()
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(payload), nil
}

func (template *Template) Revision() string {
	if template == nil {
		return ""
	}
	return template.definition.Revision
}

func (template *Template) Mode() Mode {
	if template == nil {
		return ""
	}
	return template.definition.Mode
}

func (template *Template) Projection() Projection {
	if template == nil {
		return ProjectionMetadata
	}
	return template.projection
}

func (template *Template) ResponseStatus(phase Phase) int {
	if template == nil {
		return httpStatusForPhase(phase)
	}
	response := template.definition.Response
	status := map[Phase]int{
		PhaseAccepted:  response.AcceptedStatus,
		PhasePending:   response.PendingStatus,
		PhaseSucceeded: response.SucceededStatus,
		PhaseFailed:    response.FailedStatus,
		PhaseCanceled:  response.CanceledStatus,
	}[phase]
	if status == 0 {
		return httpStatusForPhase(phase)
	}
	return status
}

func httpStatusForPhase(phase Phase) int {
	switch phase {
	case PhaseAccepted:
		return 202
	case PhaseFailed:
		return 502
	case PhaseCanceled:
		return 409
	default:
		return 200
	}
}

// Render evaluates one response template against a durable Job and a
// projected Artifact slice. The evaluator only exposes a small allow-list of
// safe canonical fields.
func (template *Template) Render(phase Phase, source jobcontrol.Job, artifacts []jobcontrol.Artifact, requestID string) ([]byte, error) {
	return template.render(phase, source, artifacts, requestID, nil)
}

// RenderBounded uses the production evaluator with a per-call work and JSON
// size budget. It is suitable for ephemeral evaluation of unpersisted templates.
func (template *Template) RenderBounded(phase Phase, source jobcontrol.Job, artifacts []jobcontrol.Artifact, requestID string, maxBytes int) ([]byte, error) {
	budget, err := newRenderBudget(maxBytes)
	if err != nil {
		return nil, err
	}
	return template.render(phase, source, artifacts, requestID, budget)
}

func (template *Template) render(phase Phase, source jobcontrol.Job, artifacts []jobcontrol.Artifact, requestID string, budget *renderBudget) ([]byte, error) {
	if template == nil {
		return nil, ErrTemplateNotFound
	}
	node, ok := template.responses[phase]
	if !ok || node == nil {
		return nil, fmt.Errorf("response phase %q is not configured", phase)
	}
	contextValue := &renderContext{job: source, artifacts: artifacts, requestID: requestID, templateRevision: template.Revision(), budget: budget}
	value, include, err := node.eval(contextValue)
	if err != nil {
		return nil, err
	}
	if !include {
		return nil, errors.New("response template resolved to no value")
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("encode rendered response: %w", err)
	}
	if budget != nil && len(encoded) > budget.maxBytes {
		return nil, errRenderBytes
	}
	return encoded, nil
}

type catalogEntry struct {
	template *Template
	active   bool
}

type catalogSnapshot struct {
	entries map[string]catalogEntry
}

// MemoryCatalog is an in-memory snapshot of compiled Client Templates.
// Templates are immutable after compilation. Updates use copy-on-write so
// request-path resolution is lock-free and always observes one complete map.
type MemoryCatalog struct {
	writes  sync.Mutex
	current atomic.Pointer[catalogSnapshot]
}

func NewMemoryCatalog(templates ...*Template) (*MemoryCatalog, error) {
	catalog := &MemoryCatalog{}
	catalog.current.Store(&catalogSnapshot{entries: make(map[string]catalogEntry, len(templates))})
	for _, template := range templates {
		if err := catalog.Register(template); err != nil {
			return nil, err
		}
	}
	return catalog, nil
}

func (catalog *MemoryCatalog) Register(template *Template) error {
	return catalog.register(template, true)
}

// RegisterRetired installs an immutable revision for reads of already-created
// Jobs while preventing new Job creation through that revision.
func (catalog *MemoryCatalog) RegisterRetired(template *Template) error {
	return catalog.register(template, false)
}

func (catalog *MemoryCatalog) register(template *Template, active bool) error {
	if catalog == nil {
		return errors.New("Client Template catalog is nil")
	}
	if template == nil {
		return errors.New("Client Template is nil")
	}
	if template.Revision() == "" {
		return errors.New("Client Template revision is required")
	}
	catalog.writes.Lock()
	defer catalog.writes.Unlock()
	next := catalog.cloneSnapshot()
	if _, exists := next.entries[template.Revision()]; exists {
		return fmt.Errorf("%w: %s", ErrInvalidDefinition, "duplicate Client Template revision")
	}
	next.entries[template.Revision()] = catalogEntry{template: template, active: active}
	catalog.current.Store(next)
	return nil
}

// ResolveForIntake resolves one template from one immutable snapshot and also
// reports whether that revision may admit a new Job. Retired revisions remain
// present so historical Jobs can still be rendered, but only published
// revisions may create new Jobs.
func (catalog *MemoryCatalog) ResolveForIntake(revision string) (*Template, bool, bool) {
	if catalog == nil {
		return nil, false, false
	}
	snapshot := catalog.current.Load()
	if snapshot == nil {
		return nil, false, false
	}
	key := strings.TrimSpace(revision)
	entry, ok := snapshot.entries[key]
	if !ok || entry.template == nil {
		return nil, false, false
	}
	return entry.template, entry.active, true
}

// ResolveForCreate distinguishes a retired revision kept for durable Job
// reads from a revision that may accept new caller requests.
func (catalog *MemoryCatalog) ResolveForCreate(revision string) (*Template, bool) {
	template, createAllowed, found := catalog.ResolveForIntake(revision)
	return template, found && createAllowed
}

func (catalog *MemoryCatalog) Resolve(revision string) (*Template, bool) {
	template, _, found := catalog.ResolveForIntake(revision)
	return template, found
}

func (catalog *MemoryCatalog) cloneSnapshot() *catalogSnapshot {
	current := catalog.current.Load()
	capacity := 1
	if current != nil {
		capacity = len(current.entries) + 1
	}
	next := &catalogSnapshot{entries: make(map[string]catalogEntry, capacity)}
	if current != nil {
		for revision, entry := range current.entries {
			next.entries[revision] = entry
		}
	}
	return next
}

// Catalog is the minimal lifecycle-aware lookup seam used by the HTTP
// adapter. Resolve includes retired revisions for existing Job reads, while
// ResolveForIntake exposes one atomic lifecycle decision for create requests.
type Catalog interface {
	Resolve(string) (*Template, bool)
	ResolveForCreate(string) (*Template, bool)
	ResolveForIntake(string) (*Template, bool, bool)
}
