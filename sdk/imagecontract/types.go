// Package imagecontract defines the experimental image-only intermediate
// contract. Built-in OpenAI/Gemini image requests opt in through the internal
// bridge; sdk/media plugins opt in explicitly and historical Jobs stay unchanged.
// JSON Schema defines wire structure; Validator adds reference and semantic
// checks. A valid contract is not evidence that a Provider can execute it.
package imagecontract

import "encoding/json"

const (
	RequestVersion = "image.request/0.1.0-draft.1"
	ResultVersion  = "image.result/0.1.0-draft.1"
)

// Request contains image intent after input bytes have entered the asset layer.
// Credentials, transport delivery, routing, and task progress live outside it.
// Optional scalars use pointers so absent, false, zero and empty stay distinct.
// Explicit null is invalid in core fields; an extension may define null itself.
type Request struct {
	SchemaVersion string        `json:"schema_version"`
	Kind          string        `json:"kind"`
	Operation     string        `json:"operation"`
	Model         string        `json:"model"`
	Messages      []Message     `json:"messages"`
	Assets        []Asset       `json:"assets,omitempty"`
	Bindings      []Binding     `json:"bindings,omitempty"`
	Generation    *Generation   `json:"generation,omitempty"`
	Output        Output        `json:"output"`
	Extensions    []Extension   `json:"extensions,omitempty"`
	Provenance    []FieldOrigin `json:"provenance,omitempty"`
}

type Message struct {
	Role  string `json:"role"`
	Parts []Part `json:"parts"`
}

// Part is a tagged union. Text, image, and extension parts are mutually
// exclusive; ordered messages and parts must never be flattened implicitly.
type Part struct {
	Type       string      `json:"type"`
	Text       *string     `json:"text,omitempty"`
	BindingID  string      `json:"binding_id,omitempty"`
	Extension  *Extension  `json:"extension,omitempty"`
	Extensions []Extension `json:"extensions,omitempty"`
}

type Asset struct {
	ID        string      `json:"id"`
	Source    AssetSource `json:"source"`
	MediaType string      `json:"media_type"`
	Pixels    *Pixels     `json:"pixels,omitempty"`
	SizeBytes *int64      `json:"size_bytes,omitempty"`
}

// IsPublicImageReference identifies a host-issued result handle, never an
// arbitrary provider reference or a URL. It carries no verified byte facts.
func (a Asset) IsPublicImageReference() bool {
	return a.Source.Kind == "provider_ref" && a.Source.Provider == "upstream" && a.Source.ScopeID == a.ID && a.Source.Reference == a.ID && a.SizeBytes == nil && a.Pixels == nil
}

// AssetSource contains either a host Artifact ID or a scoped opaque provider
// reference. ScopeID is assigned by the host, never a credential or an URL.
// A provider reference cannot be forwarded across scopes without a resolver.
type AssetSource struct {
	Kind       string `json:"kind"`
	ArtifactID string `json:"artifact_id,omitempty"`
	Provider   string `json:"provider,omitempty"`
	ScopeID    string `json:"scope_id,omitempty"`
	Reference  string `json:"reference,omitempty"`
}

type Binding struct {
	ID              string      `json:"id"`
	AssetID         string      `json:"asset_id"`
	Role            string      `json:"role"`
	TargetBindingID string      `json:"target_binding_id,omitempty"`
	Mask            *Mask       `json:"mask,omitempty"`
	Extensions      []Extension `json:"extensions,omitempty"`
}

// Mask samples are normalized to [0,1]. Selected identifies the selected
// endpoint; intermediate samples retain soft-mask semantics. Purpose separates
// editable regions from reference selection. No inversion or
// resizing happens inside contract validation.
type Mask struct {
	Channel         string `json:"channel"`
	Selected        string `json:"selected"`
	Purpose         string `json:"purpose"`
	CoordinateSpace string `json:"coordinate_space"`
}

type Generation struct {
	NegativePrompt *string       `json:"negative_prompt,omitempty"`
	Seed           *Seed         `json:"seed,omitempty"`
	Quality        *ProfileValue `json:"quality,omitempty"`
}

// Seed.Value is a decimal string, preserving integers above JavaScript's safe
// integer limit. An upstream random sentinel must map to mode=auto explicitly.
type Seed struct {
	Mode  string `json:"mode"`
	Value string `json:"value,omitempty"`
}

// ProfileValue is meaningful only under its exact, versioned model profile.
// Equal labels (such as 2K or high) do not establish cross-provider equivalence.
type ProfileValue struct {
	Profile string `json:"profile"`
	Version string `json:"version"`
	Value   string `json:"value"`
}

type Output struct {
	Count      Count     `json:"count"`
	Geometry   *Geometry `json:"geometry,omitempty"`
	MediaType  *string   `json:"media_type,omitempty"`
	Background *string   `json:"background,omitempty"`
	TextMode   *string   `json:"text_mode,omitempty"`
}

// Count counts final images, not candidates, layers, previews or HTTP calls.
type Count struct {
	Mode  string `json:"mode"`
	Value *int   `json:"value,omitempty"`
}

// OriginalPixels preserves source size for OpenAI round trips; it is not an exact output constraint.
type Geometry struct {
	OriginalPixels *Pixels       `json:"original_pixels,omitempty"`
	Mode           string        `json:"mode"`
	Pixels         *Pixels       `json:"pixels,omitempty"`
	AspectRatio    *Ratio        `json:"aspect_ratio,omitempty"`
	RatioLabel     *ProfileValue `json:"ratio_label,omitempty"`
	Resolution     *ProfileValue `json:"resolution,omitempty"`
}

type Pixels struct {
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

// Ratio is exact and dimensionless. 19.5:9 is exactly 13:6. A provider's
// nominal ratio preset (which may round to a pixel grid) uses RatioLabel.
type Ratio struct {
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

// Extension values are validated against an explicit registry snapshot. Every
// extension requires a declared consumer at planning time; unknown extensions
// are never accepted as implicitly ignorable JSON.
type Extension struct {
	Namespace string          `json:"namespace"`
	Version   string          `json:"version"`
	Value     json.RawMessage `json:"value"`
}

type FieldOrigin struct {
	Path       string  `json:"path"`
	Origin     string  `json:"origin"`
	SourcePath *string `json:"source_path,omitempty"`
	Rule       string  `json:"rule,omitempty"`
}

// Result is terminal evidence after output artifacts have been materialized.
// queued/running/provider task URLs and preview streaming are execution state,
// not terminal success. A text-only result uses outcome=no_output or refused.
type Result struct {
	SchemaVersion     string        `json:"schema_version"`
	Kind              string        `json:"kind"`
	Outcome           string        `json:"outcome"`
	Assets            []Asset       `json:"assets,omitempty"`
	Groups            []ResultGroup `json:"groups,omitempty"`
	Issues            []Issue       `json:"issues,omitempty"`
	Usage             []Measurement `json:"usage,omitempty"`
	ProviderRequestID string        `json:"provider_request_id,omitempty"`
	ProviderTaskID    string        `json:"provider_task_id,omitempty"`
	Extensions        []Extension   `json:"extensions,omitempty"`
}

type ResultGroup struct {
	ID         string       `json:"id"`
	Kind       string       `json:"kind"`
	Parts      []ResultPart `json:"parts"`
	Extensions []Extension  `json:"extensions,omitempty"`
}

type ResultPart struct {
	Type       string      `json:"type"`
	AssetID    string      `json:"asset_id,omitempty"`
	Role       string      `json:"role,omitempty"`
	Text       *string     `json:"text,omitempty"`
	Extensions []Extension `json:"extensions,omitempty"`
}

type Issue struct {
	Code      string  `json:"code"`
	Message   string  `json:"message"`
	Path      *string `json:"path,omitempty"`
	Retryable *bool   `json:"retryable,omitempty"`
}

// Measurement quantities are exact nonnegative decimals; missing usage is
// unknown, not zero. Units and source evidence are not prices or billing rules.
type Measurement struct {
	Unit      string `json:"unit"`
	Quantity  string `json:"quantity"`
	Direction string `json:"direction"`
	Source    string `json:"source"`
}
