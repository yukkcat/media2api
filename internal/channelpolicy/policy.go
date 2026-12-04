// Package channelpolicy defines the channel settings frozen with an Attempt.
// It has no dependencies on providers, storage or HTTP handlers.
package channelpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"net/textproto"
	"strconv"
	"strings"
)

type Policy struct {
	Media   Media   `json:"media"`
	Request Request `json:"request"`
	Errors  Errors  `json:"errors"`
}

type Media struct {
	// ReferenceTransport marks the protocol-driven transport policy frozen by
	// an Attempt.
	ReferenceTransport  string `json:"reference_transport,omitempty"`
	ReferenceConversion *bool  `json:"reference_conversion,omitempty"`
	ReferenceFormat     string `json:"reference_format,omitempty"`
	Delivery            string `json:"delivery,omitempty"`
	// DeliveryForced remembers whether a later artifact query may choose another format.
	DeliveryForced bool   `json:"delivery_forced,omitempty"`
	OutputFormat   string `json:"output_format,omitempty"`
	// CountMode controls final-image count semantics. INHERIT uses system
	// settings; NATIVE delegates mapping; LOCAL freezes serial single-image calls.
	CountMode              string `json:"count_mode,omitempty"`
	DefaultImageCount      int    `json:"default_image_count,omitempty"`
	MaxImageCount          int    `json:"max_image_count,omitempty"`
	LocalCountLimit        int    `json:"local_count_limit,omitempty"`
	LocalCountOverflowMode string `json:"local_count_overflow_mode,omitempty"`
	// New Attempts freeze the number of serial image calls and their one-based
	// position. Absence preserves historical LOCAL snapshots (one capped call).
	LocalImageTotal int `json:"local_image_total,omitempty"`
	LocalImageIndex int `json:"local_image_index,omitempty"`
	// DefaultCount and MaxCount are frozen system limits. They are not channel
	// overrides, but are retained with resolved route snapshots.
	DefaultCount int `json:"default_count,omitempty"`
	MaxCount     int `json:"max_count,omitempty"`
	// These modes independently select platform encoding and delivery handling.
	OutputFormatMode   string `json:"output_format_mode,omitempty"`
	ResponseFormatMode string `json:"response_format_mode,omitempty"`
	Storage            string `json:"storage,omitempty"`
	StorageProfileID   string `json:"storage_profile_id,omitempty"`
	// Channels can inherit these values. Attempts must contain their resolved values.
	OutputSaveMode       string `json:"output_save_mode,omitempty"`
	OutputRetentionHours *int   `json:"output_retention_hours,omitempty"`
	// Frozen execution values configured through System Settings.
	UploadTimeoutSeconds  int `json:"upload_timeout_seconds,omitempty"`
	ArtifactURLTTLSeconds int `json:"artifact_url_ttl_seconds,omitempty"`
}

type Request struct {
	Passthrough    bool                       `json:"passthrough,omitempty"`
	BodyEnabled    bool                       `json:"body_enabled,omitempty"`
	BodyDefaults   map[string]json.RawMessage `json:"body_defaults,omitempty"`
	BodyOverrides  map[string]json.RawMessage `json:"body_overrides,omitempty"`
	BodyRemove     []string                   `json:"body_remove,omitempty"`
	HeadersEnabled bool                       `json:"headers_enabled,omitempty"`
	Headers        map[string]string          `json:"headers,omitempty"`
}

type Errors struct {
	Rules []ErrorRule `json:"rules,omitempty"`
}

type ErrorRule struct {
	Enabled         bool   `json:"enabled"`
	Name            string `json:"name,omitempty"`
	UpstreamStatus  string `json:"upstream_status,omitempty"`
	MessageContains string `json:"message_contains,omitempty"`
	PublicStatus    int    `json:"public_status"`
	PublicMessage   string `json:"public_message"`
}

func (p Policy) Validate() error {
	if err := p.Media.Validate(); err != nil {
		return err
	}
	if err := p.Request.Validate(); err != nil {
		return err
	}
	if err := p.Errors.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(raw) > 64<<10 {
		return fmt.Errorf("channel policy must not exceed 64 KiB")
	}
	return nil
}

func (p Policy) ValidateResolved() error {
	if err := p.Media.ValidateResolved(); err != nil {
		return err
	}
	if err := p.Request.Validate(); err != nil {
		return err
	}
	if err := p.Errors.Validate(); err != nil {
		return err
	}
	return nil
}

func (m Media) Validate() error {
	if m.OutputRetentionHours != nil && (*m.OutputRetentionHours < 0 || *m.OutputRetentionHours > MaxOutputRetentionHours) {
		return fmt.Errorf("output_retention_hours must be between 0 and %d", MaxOutputRetentionHours)
	}
	if m.LocalImageTotal < 0 || m.LocalImageTotal > 100 || m.LocalImageIndex < 0 || m.LocalImageIndex > m.LocalImageTotal ||
		(m.LocalImageTotal != 0 && (m.LocalImageIndex == 0 || m.CountMode != "LOCAL")) {
		return fmt.Errorf("invalid local image unit")
	}
	if m.UploadTimeoutSeconds < 0 || m.UploadTimeoutSeconds > 600 {
		return fmt.Errorf("invalid media upload timeout")
	}
	if m.ArtifactURLTTLSeconds < 0 || m.ArtifactURLTTLSeconds > 604800 {
		return fmt.Errorf("invalid media artifact URL TTL")
	}
	for _, field := range []struct {
		name, value string
		allowed     []string
	}{
		{"reference_transport", m.ReferenceTransport, []string{"", "AUTO", "URL", "BASE64"}},
		{"reference_format", m.ReferenceFormat, []string{"", "INHERIT", "URL", "BASE64"}},
		{"delivery", m.Delivery, []string{"", "INHERIT", "REQUEST", "DEFAULT_URL", "DEFAULT_BASE64", "FORCE_URL", "FORCE_BASE64"}},
		{"output_format", m.OutputFormat, []string{"", "INHERIT", "NONE", "REQUEST", "PNG", "JPEG", "WEBP"}},
		{"count_mode", m.CountMode, []string{"", "INHERIT", "NATIVE", "LOCAL"}},
		{"local_count_overflow_mode", m.LocalCountOverflowMode, []string{"", "INHERIT", "TRUNCATE", "KEEP_ALL"}},
		{"output_format_mode", m.OutputFormatMode, []string{"", "INHERIT", "NATIVE", "LOCAL"}},
		{"response_format_mode", m.ResponseFormatMode, []string{"", "INHERIT", "NATIVE", "LOCAL"}},
		{"storage", m.Storage, []string{"", "INHERIT", "LOCAL", "S3"}},
		{"output_save_mode", m.OutputSaveMode, []string{"", "INHERIT", SaveOnDemand, SaveManaged}},
	} {
		valid := false
		for _, value := range field.allowed {
			if field.value == value {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("invalid channel %s", field.name)
		}
	}
	if m.StorageProfileID != "" && !validStorageProfileID(m.StorageProfileID) {
		return fmt.Errorf("invalid media storage_profile_id")
	}
	if m.DefaultImageCount < 0 || m.DefaultImageCount > 100 {
		return fmt.Errorf("invalid channel default_image_count")
	}
	if m.MaxImageCount < 0 || m.MaxImageCount > 100 || m.MaxImageCount > 0 && m.DefaultImageCount > 0 && m.MaxImageCount < m.DefaultImageCount {
		return fmt.Errorf("invalid channel max_image_count")
	}
	if m.LocalCountLimit < 0 || m.LocalCountLimit > 100 {
		return fmt.Errorf("invalid channel local_count_limit")
	}
	return nil
}

// ValidateResolved checks the complete media policy frozen into an Attempt.
// Raw channel configuration may omit platform-owned fields; route resolution
// must fill them before the policy can be executed or persisted as an Attempt.
func (m Media) ValidateResolved() error {
	if err := m.Validate(); err != nil {
		return err
	}
	if !ValidOutputSaveMode(m.OutputSaveMode) {
		return fmt.Errorf("resolved media policy requires a concrete output_save_mode")
	}
	if m.OutputRetentionHours == nil {
		return fmt.Errorf("resolved media policy requires output_retention_hours")
	}
	if m.ArtifactURLTTLSeconds < 1 {
		return fmt.Errorf("resolved media policy requires a positive artifact URL TTL")
	}
	if m.Storage != "LOCAL" && m.Storage != "S3" {
		return fmt.Errorf("resolved media policy requires a concrete storage target")
	}
	if m.Storage == "S3" && !validStorageProfileID(m.StorageProfileID) {
		return fmt.Errorf("resolved cloud storage requires a valid storage_profile_id")
	}
	if m.Storage == "LOCAL" && m.StorageProfileID != "" {
		return fmt.Errorf("resolved local storage must not include a storage_profile_id")
	}
	if m.Delivery != "FORCE_URL" && m.Delivery != "FORCE_BASE64" {
		return fmt.Errorf("resolved media policy requires a concrete delivery format")
	}
	if m.OutputFormat == "" || m.OutputFormat == "INHERIT" || m.OutputFormat == "REQUEST" {
		return fmt.Errorf("resolved media policy requires a concrete output format")
	}
	if m.UploadTimeoutSeconds < 1 {
		return fmt.Errorf("resolved media policy requires a positive upload timeout")
	}
	if m.CountMode == "LOCAL" && m.LocalCountLimit < 1 {
		return fmt.Errorf("resolved local count policy requires a positive local_count_limit")
	}
	return nil
}

func validStorageProfileID(value string) bool {
	if len(value) > 128 {
		return false
	}
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return value != ""
}

func (r Request) Validate() error {
	for _, body := range []map[string]json.RawMessage{r.BodyDefaults, r.BodyOverrides} {
		if len(body) > 128 {
			return fmt.Errorf("request body rules must contain at most 128 fields")
		}
		for name, value := range body {
			if strings.TrimSpace(name) == "" || len(name) > 256 || !json.Valid(value) {
				return fmt.Errorf("invalid request body field %q", name)
			}
			if protectedBodyField(name) {
				return fmt.Errorf("request body field %q is controlled by routing or task execution", name)
			}
			var decoded any
			if err := json.Unmarshal(value, &decoded); err != nil {
				return err
			}
			if err := validateBodyPatch(decoded); err != nil {
				return err
			}
		}
	}
	if len(r.BodyRemove) > 128 {
		return fmt.Errorf("too many removed request body fields")
	}
	for _, path := range r.BodyRemove {
		if !strings.HasPrefix(path, "/") || len(path) < 2 || len(path) > 512 {
			return fmt.Errorf("removed fields must be JSON pointers, for example /quality")
		}
		parts := strings.Split(path[1:], "/")
		for _, part := range parts {
			for i := 0; i < len(part); i++ {
				if part[i] == '~' {
					if i+1 >= len(part) || (part[i+1] != '0' && part[i+1] != '1') {
						return fmt.Errorf("invalid JSON pointer %q", path)
					}
					i++
				}
			}
		}
		for _, part := range parts {
			if protectedBodyField(strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")) {
				return fmt.Errorf("request body field %q is controlled by routing or task execution", path)
			}
		}
	}
	if len(r.Headers) > 32 {
		return fmt.Errorf("at most 32 additional headers are allowed")
	}
	seen := map[string]bool{}
	for name, value := range r.Headers {
		key := textproto.CanonicalMIMEHeaderKey(name)
		if !validHeaderName(name) || seen[key] || len(value) > 4096 || strings.ContainsAny(value, "\r\n\x00") {
			return fmt.Errorf("invalid or duplicate additional header %q", name)
		}
		seen[key] = true
		lower := strings.ToLower(name)
		for _, prefix := range []string{"x-amz-", "x-goog-", "x-tc-", "x-acs-", "x-signature-"} {
			if strings.HasPrefix(lower, prefix) {
				return fmt.Errorf("header %q is managed by the protocol or channel credential", name)
			}
		}
		switch strings.ToLower(name) {
		case "authorization", "proxy-authorization", "host", "cookie", "set-cookie", "connection", "content-length", "content-type", "transfer-encoding", "upgrade", "trailer", "te", "x-api-key", "api-key", "x-key", "x-goog-api-key", "x-amz-security-token", "idempotency-key", "x-idempotency-key", "x-date", "x-content-sha256", "x-security-token", "x-tc-action", "x-tc-version", "x-tc-region", "x-tc-timestamp", "x-tc-token", "x-dashscope-async", "x-dashscope-workspace", "x-media2api-protocol":
			return fmt.Errorf("header %q is managed by the protocol or channel credential", name)
		}
	}
	return nil
}

func protectedBodyField(name string) bool {
	if name == "input_image" || strings.HasPrefix(name, "input_image_") {
		return true
	}
	switch name {
	case "model", "modelId", "Model", "req_key", "n", "Num", "numVariations", "candidateCount", "sampleCount", "num_images", "num_outputs", "batch_size",
		"force_single", "sequential_image_generation", "sequential_image_generation_options",
		"image", "images", "image[]", "images[]", "mask", "image_url", "image_urls", "image_url[]", "binary_data_base64", "subject_image", "init_image", "background_reference", "light_reference", "style_image", "style_reference_urls",
		"input", "contents", "instances", "inlineData", "fileData", "ContentImage", "referenceBlobs", "subject_reference", "reference_images", "reference_images[]", "input_images", "input_images[]",
		"stream", "partial_images", "async", "webhook", "webhook_url", "webhook_secret", "callback", "callback_url", "callback_secret", "return_url":
		return true
	}
	return false
}

func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c) {
			continue
		}
		return false
	}
	return true
}

func (e Errors) Validate() error {
	if len(e.Rules) > 64 {
		return fmt.Errorf("at most 64 public error rules are allowed")
	}
	for _, rule := range e.Rules {
		if len(rule.Name) > 120 || len(rule.MessageContains) > 1024 || len(rule.PublicMessage) > 2048 || strings.TrimSpace(rule.PublicMessage) == "" {
			return fmt.Errorf("invalid public error rule text")
		}
		if rule.PublicStatus < 400 || rule.PublicStatus > 599 {
			return fmt.Errorf("public error status must be between 400 and 599")
		}
		if strings.TrimSpace(rule.UpstreamStatus) == "" && strings.TrimSpace(rule.MessageContains) == "" {
			return fmt.Errorf("an error rule needs an upstream status or message keyword")
		}
		if _, err := parseCodes(rule.UpstreamStatus); err != nil {
			return err
		}
	}
	return nil
}

func parseCodes(value string) (map[int]bool, error) {
	result := map[int]bool{}
	if strings.TrimSpace(value) == "" {
		return result, nil
	}
	if len(value) > 512 {
		return nil, fmt.Errorf("status code expression is too long")
	}
	for _, part := range strings.Split(value, ",") {
		pair := strings.Split(strings.TrimSpace(part), "-")
		if len(pair) < 1 || len(pair) > 2 {
			return nil, fmt.Errorf("invalid upstream status code expression")
		}
		start, err := strconv.Atoi(strings.TrimSpace(pair[0]))
		if err != nil || start < 100 || start > 599 {
			return nil, fmt.Errorf("upstream status codes must be between 100 and 599")
		}
		end := start
		if len(pair) == 2 {
			end, err = strconv.Atoi(strings.TrimSpace(pair[1]))
			if err != nil || end < start || end > 599 {
				return nil, fmt.Errorf("invalid upstream status code range")
			}
		}
		for code := start; code <= end; code++ {
			result[code] = true
		}
	}
	return result, nil
}

func MatchStatusCodes(expression string, status int) bool {
	if strings.TrimSpace(expression) == "" {
		return true
	}
	codes, err := parseCodes(expression)
	return err == nil && codes[status]
}

func (p Policy) Clone() Policy {
	raw, _ := json.Marshal(p)
	var clone Policy
	_ = json.Unmarshal(raw, &clone)
	return clone
}

type contextKey struct{}

func WithPolicy(ctx context.Context, policy Policy) context.Context {
	return context.WithValue(ctx, contextKey{}, policy)
}
func FromContext(ctx context.Context) Policy {
	policy, _ := ctx.Value(contextKey{}).(Policy)
	return policy
}
