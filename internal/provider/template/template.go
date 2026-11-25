// Package template implements the bounded declarative JSON Provider Protocol
// Template used by custom upstreams. A compiled Template is immutable and
// contains no executable code, filesystem access, or network policy. The
// runtime Executor below still uses the common provider.Executor seam, so a
// custom provider follows the same Attempt, retry, and Artifact lifecycle as
// the built-in OpenAI and Gemini adapters.
package template

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/templatemap"
)

const (
	// AdapterRevision is the code-backed revision of this declarative engine.
	// The user-defined Definition.Revision remains a separate exact identity.
	AdapterRevision = "custom-json/v1"

	maxDefinitionBytes  = 1 << 20
	maxRevisionBytes    = 128
	maxPathBytes        = 512
	maxHeaderCount      = 32
	maxHeaderNameBytes  = 256
	maxHeaderValueBytes = 32 << 10
	maxValueDepth       = 16
	maxValueNodes       = 512
	maxArrayItems       = 64
	maxOutputItems      = 64
	defaultImageMIME    = "image/png"
	defaultVideoMIME    = "video/mp4"
)

var (
	// ErrInvalidDefinition is returned before a template can be published or
	// used by a Provider Resolver.
	ErrInvalidDefinition        = errors.New("provider protocol template definition is invalid")
	ErrInputResolverUnavailable = errors.New("provider protocol template input resolver is unavailable")
)

// Definition is the JSON document stored by the control plane. It is
// deliberately data-only: request and response behavior is expressed through
// bounded paths and Value nodes, never through scripts or callbacks.
type Definition struct {
	Revision      string     `json:"revision"`
	Protocol      string     `json:"protocol"`
	ImageContract string     `json:"image_contract,omitempty"`
	Capability    Capability `json:"capability"`
	Submit        Operation  `json:"submit"`
	Poll          *Operation `json:"poll,omitempty"`
	Cancel        *Operation `json:"cancel,omitempty"`
}

// Capability describes the canonical fields a template promises to preserve.
// It is evaluated before Credential resolution and provider I/O.
type Capability struct {
	Kinds      []media.Kind                            `json:"kinds"`
	Operations map[media.Operation]OperationCapability `json:"operations"`
}

type OperationCapability struct {
	MinimumInputs       int                   `json:"minimum_inputs"`
	MaximumInputs       int                   `json:"maximum_inputs"` // -1 means unbounded.
	SupportsMask        bool                  `json:"supports_mask"`
	SupportsNegative    bool                  `json:"supports_negative_prompt"`
	SupportsDimensions  bool                  `json:"supports_dimensions"`
	SupportsAspectRatio bool                  `json:"supports_aspect_ratio"`
	SupportsQuality     bool                  `json:"supports_quality"`
	SupportsDuration    bool                  `json:"supports_duration"`
	ProviderOptions     map[string]OptionRule `json:"provider_options,omitempty"`
}

type OptionKind string

const (
	OptionString  OptionKind = "string"
	OptionNumber  OptionKind = "number"
	OptionInteger OptionKind = "integer"
	OptionBoolean OptionKind = "boolean"
)

type OptionRule struct {
	Kind       OptionKind `json:"kind"`
	Minimum    int64      `json:"minimum,omitempty"`
	Maximum    int64      `json:"maximum,omitempty"`
	HasMinimum bool       `json:"has_minimum,omitempty"`
	HasMaximum bool       `json:"has_maximum,omitempty"`
}

// Operation describes one HTTP exchange. Submit must contain a JSON Body;
// Poll and Cancel may omit it. Path placeholders are limited to {model} and
// {operation_id} and are URL-escaped by the Executor.
type Operation struct {
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	Headers  map[string]string `json:"headers,omitempty"`
	Body     Value             `json:"body,omitempty"`
	Response ResponseMapping   `json:"response"`
}

// MarshalJSON omits an absent Body explicitly. A Value is a struct and the
// standard encoder's omitempty rule does not omit zero structs before calling
// their Marshaler.
func (operation Operation) MarshalJSON() ([]byte, error) {
	type operationJSON struct {
		Method   string            `json:"method"`
		Path     string            `json:"path"`
		Headers  map[string]string `json:"headers,omitempty"`
		Body     json.RawMessage   `json:"body,omitempty"`
		Response ResponseMapping   `json:"response"`
	}
	encoded := operationJSON{
		Method: operation.Method, Path: operation.Path, Headers: operation.Headers,
		Response: operation.Response,
	}
	if operation.Body.kind != valueInvalid {
		body, err := json.Marshal(operation.Body)
		if err != nil {
			return nil, err
		}
		encoded.Body = body
	}
	return json.Marshal(encoded)
}

type ResponseMapping struct {
	StatusPath            string             `json:"status_path,omitempty"`
	PendingStatuses       []string           `json:"pending_statuses,omitempty"`
	CompletedStatuses     []string           `json:"completed_statuses,omitempty"`
	FailedStatuses        []string           `json:"failed_statuses,omitempty"`
	RemoteIDPath          string             `json:"remote_id_path,omitempty"`
	ProviderRequestIDPath string             `json:"provider_request_id_path,omitempty"`
	RevisedPromptPath     string             `json:"revised_prompt_path,omitempty"`
	Outputs               *OutputMapping     `json:"outputs,omitempty"`
	Error                 *ErrorMapping      `json:"error,omitempty"`
	Usage                 *UsageMapping      `json:"usage,omitempty"`
	TokenUsage            *TokenUsageMapping `json:"token_usage,omitempty"`
}

type OutputMapping struct {
	ItemsPath         string `json:"items_path"`
	DataPath          string `json:"data_path,omitempty"`
	Encoding          string `json:"encoding"` // base64 or url
	MediaTypePath     string `json:"media_type_path,omitempty"`
	RevisedPromptPath string `json:"revised_prompt_path,omitempty"`
}

type ErrorMapping struct {
	CodePath    string `json:"code_path,omitempty"`
	ParamPath   string `json:"param_path,omitempty"`
	MessagePath string `json:"message_path,omitempty"`
}

type UsageMapping struct {
	InputPath  string `json:"input_path,omitempty"`
	OutputPath string `json:"output_path,omitempty"`
	Unit       string `json:"unit,omitempty"`
}

type TokenUsageMapping struct {
	InputPath  string `json:"input_path,omitempty"`
	OutputPath string `json:"output_path,omitempty"`
	TotalPath  string `json:"total_path,omitempty"`
}

// Value is a bounded JSON construction node. Ordinary JSON values are
// literals/objects/arrays. Special objects are:
//
//	{"$ref":"request.prompt"}
//	{"$base64":"input[0]"}
//	{"$for_each":{"path":"request.inputs","item":{...}}}
//	{"$omit_if_empty":{...}}
//
// References are resolved against an allow-listed canonical context. The
// explicit forms preserve JSON number precision and avoid string interpolation
// or accidental template injection.
type Value struct {
	enum      *templatemap.Enum
	kind      valueKind
	literal   json.RawMessage
	ref       string
	base64Ref string
	forEach   *forEachValue
	optional  *Value
	object    map[string]Value
	array     []Value
}

type valueKind uint8

const (
	valueInvalid valueKind = iota
	valueLiteral
	valueObject
	valueArray
	valueRef
	valueBase64
	valueForEach
	valueOptional
	valueMissingOptional
	valueEnum
)

type forEachValue struct {
	path string
	item Value
}

// UnmarshalJSON parses the data-only node syntax and rejects unknown control
// keys. Definition decoding uses this method, so templates loaded from the
// database receive the same validation as templates supplied by an operator.
func (value *Value) UnmarshalJSON(raw []byte) error {
	if value == nil {
		return fmt.Errorf("nil template Value")
	}
	parsed, err := parseValue(raw, 0, new(int))
	if err != nil {
		return err
	}
	*value = parsed
	return nil
}

// MarshalJSON emits the same data-only syntax accepted by UnmarshalJSON.
// Value deliberately keeps its implementation fields private, so an
// explicit marshaler is required for database/API round-trips.
func (value Value) MarshalJSON() ([]byte, error) {
	switch value.kind {
	case valueLiteral:
		if len(value.literal) == 0 || !json.Valid(value.literal) {
			return nil, fmt.Errorf("template literal is invalid JSON")
		}
		return append([]byte(nil), value.literal...), nil
	case valueEnum:
		return json.Marshal(map[string]any{"$enum": value.enum})
	case valueRef:
		return json.Marshal(map[string]string{"$ref": value.ref})
	case valueBase64:
		return json.Marshal(map[string]string{"$base64": value.base64Ref})
	case valueForEach:
		if value.forEach == nil {
			return nil, errors.New("template for-each declaration is missing")
		}
		return json.Marshal(map[string]any{"$for_each": map[string]any{
			"path": value.forEach.path,
			"item": value.forEach.item,
		}})
	case valueMissingOptional:
		if value.optional == nil {
			return nil, fmt.Errorf("missing optional reference")
		}
		return json.Marshal(map[string]Value{"$omit_if_missing": *value.optional})
	case valueOptional:
		if value.optional == nil {
			return nil, errors.New("template optional value is missing")
		}
		return json.Marshal(map[string]any{"$omit_if_empty": *value.optional})
	case valueObject:
		if value.object == nil {
			return []byte("{}"), nil
		}
		return json.Marshal(value.object)
	case valueArray:
		return json.Marshal(value.array)
	default:
		return nil, errors.New("template value kind is invalid")
	}
}

func parseValue(raw []byte, depth int, nodes *int) (Value, error) {
	if depth > maxValueDepth {
		return Value{}, fmt.Errorf("template value nesting exceeds %d", maxValueDepth)
	}
	(*nodes)++
	if *nodes > maxValueNodes {
		return Value{}, fmt.Errorf("template value node count exceeds %d", maxValueNodes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return Value{}, fmt.Errorf("template value is empty")
	}
	var generic any
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&generic); err != nil {
		return Value{}, fmt.Errorf("template value is not valid JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return Value{}, fmt.Errorf("template value contains trailing JSON")
	}
	if object, ok := generic.(map[string]any); ok {
		return parseControlOrObject(object, trimmed, depth, nodes)
	}
	if array, ok := generic.([]any); ok {
		values := make([]Value, 0, len(array))
		for index := range array {
			item, err := parseValue(arrayElementRaw(trimmed, index), depth+1, nodes)
			if err != nil {
				return Value{}, fmt.Errorf("template array item %d: %w", index, err)
			}
			values = append(values, item)
		}
		return Value{kind: valueArray, array: values}, nil
	}
	return Value{kind: valueLiteral, literal: append(json.RawMessage(nil), trimmed...)}, nil
}

// arrayElementRaw re-marshals one element only after the top-level decoder has
// established that it is an array. This keeps Value independent of a second
// public JSON AST while retaining exact scalar JSON values where possible.
func arrayElementRaw(raw []byte, index int) []byte {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var values []json.RawMessage
	if err := decoder.Decode(&values); err != nil || index < 0 || index >= len(values) {
		return []byte("null")
	}
	return values[index]
}

func parseControlOrObject(object map[string]any, raw []byte, depth int, nodes *int) (Value, error) {
	controlCount := 0
	for key := range object {
		if strings.HasPrefix(key, "$") {
			controlCount++
		}
	}
	if controlCount == 0 {
		result := Value{kind: valueObject, object: make(map[string]Value, len(object))}
		members := make(map[string]json.RawMessage, len(object))
		if err := json.Unmarshal(raw, &members); err != nil {
			return Value{}, fmt.Errorf("template object cannot be decoded: %w", err)
		}
		for key, member := range members {
			if strings.TrimSpace(key) == "" || len(key) > maxPathBytes {
				return Value{}, fmt.Errorf("template object key is invalid")
			}
			parsed, err := parseValue(member, depth+1, nodes)
			if err != nil {
				return Value{}, fmt.Errorf("template object field %q: %w", key, err)
			}
			result.object[key] = parsed
		}
		return result, nil
	}
	if controlCount != len(object) {
		return Value{}, fmt.Errorf("template control object cannot mix $ controls with ordinary fields")
	}
	if declaration, ok := object["$enum"]; ok {
		if len(object) != 1 {
			return Value{}, fmt.Errorf("$enum cannot contain other controls")
		}
		rule, err := templatemap.CompileEnum(declaration, depth, nodes)
		if err != nil {
			return Value{}, err
		}
		return Value{kind: valueEnum, ref: rule.Ref(), enum: rule}, nil
	}
	if rawRef, ok := object["$ref"]; ok {
		if len(object) != 1 {
			return Value{}, fmt.Errorf("$ref object cannot contain other controls")
		}
		ref, ok := rawRef.(string)
		if !ok || strings.TrimSpace(ref) == "" {
			return Value{}, fmt.Errorf("$ref must be a non-empty string")
		}
		return Value{kind: valueRef, ref: strings.TrimSpace(ref)}, nil
	}
	if rawRef, ok := object["$base64"]; ok {
		if len(object) != 1 {
			return Value{}, fmt.Errorf("$base64 object cannot contain other controls")
		}
		ref, ok := rawRef.(string)
		if !ok || strings.TrimSpace(ref) == "" {
			return Value{}, fmt.Errorf("$base64 must be a non-empty string")
		}
		return Value{kind: valueBase64, base64Ref: strings.TrimSpace(ref)}, nil
	}
	if rawForEach, ok := object["$for_each"]; ok {
		if len(object) != 1 {
			return Value{}, fmt.Errorf("$for_each object cannot contain other controls")
		}
		encoded, err := json.Marshal(rawForEach)
		if err != nil {
			return Value{}, fmt.Errorf("$for_each cannot be encoded")
		}
		var declaration struct {
			Path string          `json:"path"`
			Item json.RawMessage `json:"item"`
		}
		if err := json.Unmarshal(encoded, &declaration); err != nil || strings.TrimSpace(declaration.Path) == "" || len(declaration.Item) == 0 {
			return Value{}, fmt.Errorf("$for_each requires path and item")
		}
		item, err := parseValue(declaration.Item, depth+1, nodes)
		if err != nil {
			return Value{}, fmt.Errorf("$for_each item: %w", err)
		}
		return Value{kind: valueForEach, forEach: &forEachValue{path: strings.TrimSpace(declaration.Path), item: item}}, nil
	}
	if rawOptional, ok := object["$omit_if_missing"]; ok {
		if len(object) != 1 {
			return Value{}, fmt.Errorf("$omit_if_missing object cannot contain other controls")
		}
		encoded, err := json.Marshal(rawOptional)
		if err != nil {
			return Value{}, fmt.Errorf("$omit_if_missing cannot be encoded")
		}
		inner, err := parseValue(encoded, depth+1, nodes)
		if err != nil {
			return Value{}, fmt.Errorf("$omit_if_missing value: %w", err)
		}
		return Value{kind: valueMissingOptional, optional: &inner}, nil
	}
	if rawOptional, ok := object["$omit_if_empty"]; ok {
		if len(object) != 1 {
			return Value{}, fmt.Errorf("$omit_if_empty object cannot contain other controls")
		}
		encoded, err := json.Marshal(rawOptional)
		if err != nil {
			return Value{}, fmt.Errorf("$omit_if_empty cannot be encoded")
		}
		inner, err := parseValue(encoded, depth+1, nodes)
		if err != nil {
			return Value{}, fmt.Errorf("$omit_if_empty value: %w", err)
		}
		return Value{kind: valueOptional, optional: &inner}, nil
	}
	return Value{}, fmt.Errorf("unknown template control key")
}

// CompileJSON decodes and validates one complete template definition. The
// byte limit is checked before decoding so a malformed oversized document
// cannot consume unbounded parser memory.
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

// Template is the immutable, validated runtime form of a Definition.
type Template struct {
	definition Definition
}

func Compile(definition Definition) (*Template, error) {
	definition = normalizeDefinition(definition)
	if err := validateDefinition(definition); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDefinition, err)
	}
	return &Template{definition: cloneDefinition(definition)}, nil
}

func normalizeDefinition(definition Definition) Definition {
	definition.Protocol = strings.ToUpper(strings.TrimSpace(definition.Protocol))
	definition.Revision = strings.TrimSpace(definition.Revision)
	definition.Submit = normalizeOperation(definition.Submit)
	if definition.Poll != nil {
		poll := normalizeOperation(*definition.Poll)
		definition.Poll = &poll
	}
	if definition.Cancel != nil {
		cancel := normalizeOperation(*definition.Cancel)
		definition.Cancel = &cancel
	}
	return definition
}

func normalizeOperation(operation Operation) Operation {
	operation.Method = strings.ToUpper(strings.TrimSpace(operation.Method))
	operation.Path = strings.TrimSpace(operation.Path)
	operation.Response = normalizeResponse(operation.Response)
	if operation.Headers != nil {
		headers := make(map[string]string, len(operation.Headers))
		for name, value := range operation.Headers {
			headers[strings.TrimSpace(name)] = value
		}
		operation.Headers = headers
	}
	return operation
}

func normalizeResponse(mapping ResponseMapping) ResponseMapping {
	mapping.StatusPath = strings.TrimSpace(mapping.StatusPath)
	mapping.RemoteIDPath = strings.TrimSpace(mapping.RemoteIDPath)
	mapping.ProviderRequestIDPath = strings.TrimSpace(mapping.ProviderRequestIDPath)
	mapping.RevisedPromptPath = strings.TrimSpace(mapping.RevisedPromptPath)
	mapping.PendingStatuses = normalizeStatuses(mapping.PendingStatuses)
	mapping.CompletedStatuses = normalizeStatuses(mapping.CompletedStatuses)
	mapping.FailedStatuses = normalizeStatuses(mapping.FailedStatuses)
	if mapping.Outputs != nil {
		outputs := *mapping.Outputs
		outputs.ItemsPath = strings.TrimSpace(outputs.ItemsPath)
		outputs.DataPath = strings.TrimSpace(outputs.DataPath)
		outputs.Encoding = strings.ToLower(strings.TrimSpace(outputs.Encoding))
		outputs.MediaTypePath = strings.TrimSpace(outputs.MediaTypePath)
		outputs.RevisedPromptPath = strings.TrimSpace(outputs.RevisedPromptPath)
		mapping.Outputs = &outputs
	}
	if mapping.Error != nil {
		errorMapping := *mapping.Error
		errorMapping.CodePath = strings.TrimSpace(errorMapping.CodePath)
		errorMapping.ParamPath = strings.TrimSpace(errorMapping.ParamPath)
		errorMapping.MessagePath = strings.TrimSpace(errorMapping.MessagePath)
		mapping.Error = &errorMapping
	}
	if mapping.Usage != nil {
		usage := *mapping.Usage
		usage.InputPath = strings.TrimSpace(usage.InputPath)
		usage.OutputPath = strings.TrimSpace(usage.OutputPath)
		usage.Unit = strings.TrimSpace(usage.Unit)
		mapping.Usage = &usage
	}
	return mapping
}

func normalizeStatuses(statuses []string) []string {
	if statuses == nil {
		return nil
	}
	result := make([]string, 0, len(statuses))
	for _, status := range statuses {
		status = strings.TrimSpace(status)
		if status != "" {
			result = append(result, status)
		}
	}
	return result
}

func (template *Template) Definition() Definition {
	if template == nil {
		return Definition{}
	}
	return cloneDefinition(template.definition)
}

func (template *Template) Revision() string {
	if template == nil {
		return ""
	}
	return template.definition.Revision
}

func validateDefinition(definition Definition) error {
	if err := validateImageTemplate(definition); err != nil {
		return err
	}
	if strings.TrimSpace(definition.Protocol) != "CUSTOM" {
		return fmt.Errorf("protocol must be CUSTOM")
	}
	definition.Revision = strings.TrimSpace(definition.Revision)
	if definition.Revision == "" || len(definition.Revision) > maxRevisionBytes || strings.ContainsAny(definition.Revision, "\r\n\t") {
		return fmt.Errorf("revision must be non-empty and at most %d bytes", maxRevisionBytes)
	}
	if err := definition.Capability.validate(); err != nil {
		return fmt.Errorf("capability: %w", err)
	}
	if err := validateOperation("submit", definition.Submit, true, false); err != nil {
		return err
	}
	if definition.Poll != nil {
		if err := validateOperation("poll", *definition.Poll, false, true); err != nil {
			return err
		}
	}
	if definition.Cancel != nil {
		if err := validateOperation("cancel", *definition.Cancel, false, true); err != nil {
			return err
		}
	}
	return nil
}

func (capability Capability) validate() error {
	if len(capability.Kinds) == 0 || len(capability.Kinds) > 4 {
		return fmt.Errorf("at least one and at most four media kinds are required")
	}
	kinds := make(map[media.Kind]struct{}, len(capability.Kinds))
	for _, kind := range capability.Kinds {
		if !kind.Valid() {
			return fmt.Errorf("invalid media kind %q", kind)
		}
		if _, exists := kinds[kind]; exists {
			return fmt.Errorf("duplicate media kind %q", kind)
		}
		kinds[kind] = struct{}{}
	}
	if len(capability.Operations) == 0 {
		return fmt.Errorf("at least one operation capability is required")
	}
	for operation, profile := range capability.Operations {
		if !operation.Valid() {
			return fmt.Errorf("invalid operation %q", operation)
		}
		if profile.MinimumInputs < 0 || profile.MaximumInputs < -1 || profile.MaximumInputs >= 0 && profile.MaximumInputs < profile.MinimumInputs {
			return fmt.Errorf("invalid input bounds for %q", operation)
		}
		for name, rule := range profile.ProviderOptions {
			if err := validateOptionRule(name, rule); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateOptionRule(name string, rule OptionRule) error {
	if !validOptionName(name) {
		return fmt.Errorf("provider option name %q is invalid", name)
	}
	switch rule.Kind {
	case OptionString, OptionNumber, OptionInteger, OptionBoolean:
	default:
		return fmt.Errorf("provider option %q has invalid kind %q", name, rule.Kind)
	}
	if rule.HasMinimum && rule.HasMaximum && rule.Minimum > rule.Maximum {
		return fmt.Errorf("provider option %q has an inverted range", name)
	}
	if rule.Kind != OptionInteger && (rule.HasMinimum || rule.HasMaximum) {
		return fmt.Errorf("provider option %q ranges require integer kind", name)
	}
	return nil
}

func validateOperation(name string, operation Operation, bodyRequired, operationIDAllowed bool) error {
	method := strings.ToUpper(strings.TrimSpace(operation.Method))
	if !validMethod(method) {
		return fmt.Errorf("%s method is invalid", name)
	}
	if err := validatePath(operation.Path, operationIDAllowed, name); err != nil {
		return err
	}
	if err := validateHeaders(operation.Headers); err != nil {
		return fmt.Errorf("%s headers: %w", name, err)
	}
	if bodyRequired {
		if operation.Body.kind == valueInvalid {
			return fmt.Errorf("%s body is required", name)
		}
		if method == http.MethodGet || method == http.MethodHead {
			return fmt.Errorf("%s cannot carry a JSON body with %s", name, method)
		}
	}
	if operation.Body.kind != valueInvalid {
		if method == http.MethodGet || method == http.MethodHead {
			return fmt.Errorf("%s cannot carry a JSON body with %s", name, method)
		}
		if err := validateValue(operation.Body, 0, new(int)); err != nil {
			return fmt.Errorf("%s body: %w", name, err)
		}
	}
	if err := operation.Response.validate(name); err != nil {
		return err
	}
	return nil
}

func validatePath(pathValue string, operationIDAllowed bool, name string) error {
	pathValue = strings.TrimSpace(pathValue)
	if pathValue == "" || len(pathValue) > maxPathBytes || !strings.HasPrefix(pathValue, "/") {
		return fmt.Errorf("%s path must be an absolute relative path of at most %d bytes", name, maxPathBytes)
	}
	parsed, err := url.Parse(pathValue)
	if err != nil || parsed.Host != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.Contains(pathValue, "\\") {
		return fmt.Errorf("%s path contains a forbidden URL component", name)
	}
	for _, placeholder := range extractPlaceholders(pathValue) {
		switch placeholder {
		case "model":
		case "operation_id":
			if !operationIDAllowed {
				return fmt.Errorf("%s path cannot use {operation_id}", name)
			}
		default:
			return fmt.Errorf("%s path contains unknown placeholder", name)
		}
	}
	return nil
}

func extractPlaceholders(value string) []string {
	result := make([]string, 0, 2)
	for {
		start := strings.IndexByte(value, '{')
		if start < 0 {
			break
		}
		end := strings.IndexByte(value[start+1:], '}')
		if end < 0 {
			result = append(result, "")
			break
		}
		end += start + 1
		result = append(result, value[start+1:end])
		value = value[end+1:]
	}
	return result
}

func validateHeaders(headers map[string]string) error {
	if len(headers) > maxHeaderCount {
		return fmt.Errorf("too many headers")
	}
	for name, value := range headers {
		trimmedName := strings.TrimSpace(name)
		if trimmedName == "" || len(trimmedName) > maxHeaderNameBytes || !validHeaderName(trimmedName) {
			return fmt.Errorf("header name is invalid")
		}
		if len(value) > maxHeaderValueBytes || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("header %q value is invalid", trimmedName)
		}
		if isProtectedHeader(trimmedName) {
			return fmt.Errorf("header %q is reserved", trimmedName)
		}
	}
	return nil
}

func validHeaderName(value string) bool {
	for _, character := range value {
		if character > 0x7f || ((character < 'a' || character > 'z') && (character < 'A' || character > 'Z') && (character < '0' || character > '9') && !strings.ContainsRune("!#$%&'*+-.^_`|~", character)) {
			return false
		}
	}
	return true
}

func isProtectedHeader(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "accept", "authorization", "connection", "content-length", "content-type", "host", "idempotency-key", "keep-alive", "proxy-authenticate", "proxy-authorization", "proxy-connection", "te", "trailer", "transfer-encoding", "upgrade", "x-api-key", "x-goog-api-key":
		return true
	default:
		return false
	}
}

func validMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
		return true
	default:
		return false
	}
}

func validOptionName(name string) bool {
	if name == "" || len(name) > 128 || strings.ContainsAny(name, " \t\r\n") {
		return false
	}
	for _, character := range name {
		if character > unicode.MaxASCII || (!unicode.IsLetter(character) && !unicode.IsDigit(character) && character != '_' && character != '-' && character != '.') {
			return false
		}
	}
	return true
}

func validateValue(value Value, depth int, nodes *int) error {
	if value.kind == valueInvalid {
		return fmt.Errorf("value is invalid")
	}
	if depth > maxValueDepth {
		return fmt.Errorf("value nesting exceeds %d", maxValueDepth)
	}
	*nodes++
	if *nodes > maxValueNodes {
		return fmt.Errorf("value node count exceeds %d", maxValueNodes)
	}
	switch value.kind {
	case valueLiteral:
		if len(value.literal) == 0 || !json.Valid(value.literal) {
			return fmt.Errorf("literal is invalid JSON")
		}
	case valueEnum:
		if value.enum == nil {
			return fmt.Errorf("missing enum")
		}
		return validateReference(value.ref, false)
	case valueRef:
		return validateReference(value.ref, false)
	case valueBase64:
		return validateReference(value.base64Ref, true)
	case valueObject:
		if len(value.object) > maxArrayItems*4 {
			return fmt.Errorf("object has too many fields")
		}
		for key, child := range value.object {
			if key == "" || len(key) > maxPathBytes {
				return fmt.Errorf("object key is invalid")
			}
			if err := validateValue(child, depth+1, nodes); err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
		}
	case valueArray:
		if len(value.array) > maxArrayItems {
			return fmt.Errorf("array has too many items")
		}
		for index, child := range value.array {
			if err := validateValue(child, depth+1, nodes); err != nil {
				return fmt.Errorf("array item %d: %w", index, err)
			}
		}
	case valueForEach:
		if value.forEach == nil {
			return fmt.Errorf("for-each declaration is missing")
		}
		if value.forEach.path != "request.inputs" && value.forEach.path != "image.inputs" {
			return fmt.Errorf("for-each path must be request.inputs")
		}
		if err := validateValue(value.forEach.item, depth+1, nodes); err != nil {
			return fmt.Errorf("for-each item: %w", err)
		}
	case valueOptional, valueMissingOptional:
		if value.optional == nil {
			return fmt.Errorf("optional value is missing")
		}
		if err := validateValue(*value.optional, depth+1, nodes); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown value kind")
	}
	return nil
}

func validateReference(reference string, base64Reference bool) error {
	reference = strings.TrimSpace(reference)
	if reference == "" || len(reference) > maxPathBytes || strings.ContainsAny(reference, " \t\r\n") {
		return fmt.Errorf("template reference is invalid")
	}
	if base64Reference {
		if reference == "input" || reference == "mask" || reference == "current_input" {
			return nil
		}
		if strings.HasPrefix(reference, "input[") {
			if _, err := parseIndexedInputReference(reference, true); err == nil {
				return nil
			}
		}
		return fmt.Errorf("$base64 reference must target an input or mask")
	}
	if imageScalarReference(reference) || imageInputReference(reference) || reference == "route.model" {
		return nil
	}
	switch reference {
	case "request.request_id", "request.kind", "request.operation", "request.public_model_id",
		"request.prompt", "request.negative_prompt", "request.output.count", "request.output.width",
		"request.output.height", "request.output.aspect_ratio", "request.output.quality",
		"request.output.duration_seconds", "request.inputs", "request.mask.artifact_id",
		"input.artifact_id", "input.base64", "input.media_type", "input.filename", "input.size_bytes",
		"mask.artifact_id", "mask.base64", "mask.media_type", "mask.filename", "mask.size_bytes",
		"remote.id", "remote.provider_request_id":
		return nil
	}
	if strings.HasPrefix(reference, "request.provider_options.") {
		name := strings.TrimPrefix(reference, "request.provider_options.")
		if !validOptionName(name) {
			return fmt.Errorf("provider option reference is invalid")
		}
		return nil
	}
	if strings.HasPrefix(reference, "input[") {
		if _, err := parseIndexedInputReference(reference, false); err != nil {
			return err
		}
		return nil
	}
	return fmt.Errorf("reference root is not allow-listed")
}

func parseIndexedInputReference(reference string, base64Reference bool) (int, error) {
	open := len("input[")
	if !strings.HasPrefix(reference, "input[") {
		return 0, fmt.Errorf("input reference index is invalid")
	}
	close := strings.IndexByte(reference[open:], ']')
	if close < 1 {
		return 0, fmt.Errorf("input reference index is invalid")
	}
	close += open
	for _, character := range reference[open:close] {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("input reference index is invalid")
		}
	}
	index, err := strconv.Atoi(reference[open:close])
	if err != nil || index < 0 {
		return 0, fmt.Errorf("input reference index is invalid")
	}
	suffix := reference[close+1:]
	if base64Reference {
		if suffix != "" {
			return 0, fmt.Errorf("$base64 input reference cannot have a field suffix")
		}
		return index, nil
	}
	switch suffix {
	case ".artifact_id", ".base64", ".media_type", ".filename", ".size_bytes":
		return index, nil
	default:
		return 0, fmt.Errorf("input reference field is invalid")
	}
}

func (mapping ResponseMapping) validate(name string) error {
	for label, pathValue := range map[string]string{
		"status_path":              mapping.StatusPath,
		"remote_id_path":           mapping.RemoteIDPath,
		"provider_request_id_path": mapping.ProviderRequestIDPath,
		"revised_prompt_path":      mapping.RevisedPromptPath,
	} {
		if pathValue != "" {
			if err := validateResponsePath(pathValue); err != nil {
				return fmt.Errorf("%s %s: %w", name, label, err)
			}
		}
	}
	if len(mapping.PendingStatuses) > maxArrayItems || len(mapping.CompletedStatuses) > maxArrayItems || len(mapping.FailedStatuses) > maxArrayItems {
		return fmt.Errorf("%s response has too many status values", name)
	}
	if mapping.Outputs != nil {
		if err := mapping.Outputs.validate(name); err != nil {
			return err
		}
	}
	if mapping.Error != nil {
		for label, pathValue := range map[string]string{"code_path": mapping.Error.CodePath, "param_path": mapping.Error.ParamPath, "message_path": mapping.Error.MessagePath} {
			if pathValue != "" {
				if err := validateResponsePath(pathValue); err != nil {
					return fmt.Errorf("%s error %s: %w", name, label, err)
				}
			}
		}
	}
	if mapping.Usage != nil {
		if mapping.Usage.InputPath == "" && mapping.Usage.OutputPath == "" {
			return fmt.Errorf("%s usage requires input_path or output_path", name)
		}
		for label, pathValue := range map[string]string{"input_path": mapping.Usage.InputPath, "output_path": mapping.Usage.OutputPath} {
			if pathValue != "" {
				if err := validateResponsePath(pathValue); err != nil {
					return fmt.Errorf("%s usage %s: %w", name, label, err)
				}
			}
		}
		if mapping.Usage.Unit != "" && !validOptionName(mapping.Usage.Unit) {
			return fmt.Errorf("%s usage unit is invalid", name)
		}
	}
	if mapping.TokenUsage != nil {
		if mapping.TokenUsage.InputPath == "" && mapping.TokenUsage.OutputPath == "" && mapping.TokenUsage.TotalPath == "" {
			return fmt.Errorf("%s token_usage requires at least one token path", name)
		}
		for label, pathValue := range map[string]string{
			"input_path":  mapping.TokenUsage.InputPath,
			"output_path": mapping.TokenUsage.OutputPath,
			"total_path":  mapping.TokenUsage.TotalPath,
		} {
			if pathValue != "" {
				if err := validateResponsePath(pathValue); err != nil {
					return fmt.Errorf("%s token_usage %s: %w", name, label, err)
				}
			}
		}
	}
	return nil
}

func (mapping OutputMapping) validate(name string) error {
	if strings.TrimSpace(mapping.ItemsPath) == "" {
		return fmt.Errorf("%s output items_path is required", name)
	}
	if err := validateResponsePath(mapping.ItemsPath); err != nil {
		return fmt.Errorf("%s output items_path: %w", name, err)
	}
	if mapping.DataPath != "" {
		if err := validateResponsePath(mapping.DataPath); err != nil {
			return fmt.Errorf("%s output data_path: %w", name, err)
		}
	}
	switch strings.ToLower(strings.TrimSpace(mapping.Encoding)) {
	case "base64", "url":
	default:
		return fmt.Errorf("%s output encoding must be base64 or url", name)
	}
	if mapping.MediaTypePath != "" {
		if err := validateResponsePath(mapping.MediaTypePath); err != nil {
			return fmt.Errorf("%s output media_type_path: %w", name, err)
		}
	}
	if mapping.RevisedPromptPath != "" {
		if err := validateResponsePath(mapping.RevisedPromptPath); err != nil {
			return fmt.Errorf("%s output revised_prompt_path: %w", name, err)
		}
	}
	return nil
}

func validateResponsePath(pathValue string) error {
	if len(pathValue) > maxPathBytes || strings.ContainsAny(pathValue, " \t\r\n$") {
		return fmt.Errorf("response path is invalid")
	}
	if pathValue == "" {
		return nil
	}
	for _, part := range strings.Split(pathValue, ".") {
		if part == "" {
			return fmt.Errorf("response path contains an empty segment")
		}
		if strings.Contains(part, "[") {
			open := strings.IndexByte(part, '[')
			if !strings.HasSuffix(part, "]") || open == 0 {
				return fmt.Errorf("response path array syntax is invalid")
			}
			index := part[open+1 : len(part)-1]
			if index != "*" {
				if _, err := strconv.Atoi(index); err != nil || strings.HasPrefix(index, "-") {
					return fmt.Errorf("response path array index is invalid")
				}
			}
			part = part[:open]
		}
		if part == "" || strings.ContainsAny(part, "[]{}") {
			return fmt.Errorf("response path segment is invalid")
		}
	}
	return nil
}

func cloneDefinition(source Definition) Definition {
	result := source
	result.Capability.Kinds = append([]media.Kind(nil), source.Capability.Kinds...)
	result.Capability.Operations = make(map[media.Operation]OperationCapability, len(source.Capability.Operations))
	for operation, profile := range source.Capability.Operations {
		profile.ProviderOptions = cloneOptions(profile.ProviderOptions)
		result.Capability.Operations[operation] = profile
	}
	result.Submit = cloneOperation(source.Submit)
	if source.Poll != nil {
		poll := cloneOperation(*source.Poll)
		result.Poll = &poll
	}
	if source.Cancel != nil {
		cancel := cloneOperation(*source.Cancel)
		result.Cancel = &cancel
	}
	return result
}

func cloneOptions(source map[string]OptionRule) map[string]OptionRule {
	if source == nil {
		return nil
	}
	result := make(map[string]OptionRule, len(source))
	for key, value := range source {
		result[key] = value
	}
	return result
}

func cloneOperation(source Operation) Operation {
	result := source
	if source.Headers != nil {
		result.Headers = make(map[string]string, len(source.Headers))
		for key, value := range source.Headers {
			result.Headers[key] = value
		}
	}
	result.Body = cloneValue(source.Body)
	result.Response = cloneResponse(source.Response)
	return result
}

func cloneResponse(source ResponseMapping) ResponseMapping {
	result := source
	result.PendingStatuses = append([]string(nil), source.PendingStatuses...)
	result.CompletedStatuses = append([]string(nil), source.CompletedStatuses...)
	result.FailedStatuses = append([]string(nil), source.FailedStatuses...)
	if source.Outputs != nil {
		output := *source.Outputs
		result.Outputs = &output
	}
	if source.Error != nil {
		errorMapping := *source.Error
		result.Error = &errorMapping
	}
	if source.Usage != nil {
		usage := *source.Usage
		result.Usage = &usage
	}
	if source.TokenUsage != nil {
		usage := *source.TokenUsage
		result.TokenUsage = &usage
	}
	return result
}

func cloneValue(source Value) Value {
	result := source
	if source.literal != nil {
		result.literal = append(json.RawMessage(nil), source.literal...)
	}
	if source.object != nil {
		result.object = make(map[string]Value, len(source.object))
		for key, child := range source.object {
			result.object[key] = cloneValue(child)
		}
	}
	if source.array != nil {
		result.array = make([]Value, len(source.array))
		for index, child := range source.array {
			result.array[index] = cloneValue(child)
		}
	}
	if source.forEach != nil {
		result.forEach = &forEachValue{path: source.forEach.path, item: cloneValue(source.forEach.item)}
	}
	if source.optional != nil {
		optional := cloneValue(*source.optional)
		result.optional = &optional
	}
	return result
}

// PlanSubmission implements the pure provider capability seam.
func (template *Template) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if template == nil {
		return provider.UnsupportedCapability("provider.template", "No custom Protocol Template is deployed")
	}
	if snapshot.Protocol != "" && !strings.EqualFold(snapshot.Protocol, "CUSTOM") {
		return provider.UnsupportedCapability("provider.protocol", "The frozen Route does not use a custom Provider Protocol")
	}
	if snapshot.AdapterRevision != AdapterRevision {
		return provider.UnsupportedCapability("provider.adapter_revision", "The frozen Route does not use the deployed custom JSON Adapter revision")
	}
	if snapshot.TemplateRevision != template.definition.Revision {
		return provider.UnsupportedCapability("provider.template_revision", "The frozen Route does not use this exact Protocol Template revision")
	}
	request := snapshot.Request
	if request.ImageContract != nil {
		if template.definition.ImageContract == "" {
			return provider.UnsupportedCapability("image_contract", "This template has not declared an image intermediate contract")
		}
		projected, err := template.imageRequest(request)
		if err != nil {
			return provider.UnsupportedCapability("image_contract", err.Error())
		}
		request = projected
		if snapshot.Request.ImageCodecRevision == media.ImageCodecRevision {
			// The IR mapping determines optional field support; legacy boolean
			// capability flags must not reject fields that were actually mapped.
			request.NegativePrompt = ""
			request.Output.Width, request.Output.Height = 0, 0
			request.Output.AspectRatio, request.Output.Quality = "", ""
		}
	} else if template.definition.ImageContract != "" {
		return provider.UnsupportedCapability("image_contract", "This template requires an image intermediate request")
	}
	return evaluateCapability(template.definition.Capability, request)
}

func evaluateCapability(capability Capability, request media.Request) provider.CapabilityDecision {
	kindSupported := false
	for _, kind := range capability.Kinds {
		if kind == request.Kind {
			kindSupported = true
			break
		}
	}
	if !kindSupported {
		return provider.UnsupportedCapability("media_kind", "The selected custom Route cannot encode this media kind")
	}
	profile, ok := capability.Operations[request.Operation]
	if !ok {
		return provider.UnsupportedCapability("operation", "The selected custom Route cannot encode this operation")
	}
	if len(request.Inputs) < profile.MinimumInputs || profile.MaximumInputs >= 0 && len(request.Inputs) > profile.MaximumInputs {
		return provider.UnsupportedCapability("inputs", "The selected custom Route cannot encode this number of input Artifacts")
	}
	if request.Mask != nil && !profile.SupportsMask {
		return provider.UnsupportedCapability("mask", "The selected custom Route cannot encode an image mask losslessly")
	}
	if request.NegativePrompt != "" && !profile.SupportsNegative {
		return provider.UnsupportedCapability("negative_prompt", "The selected custom Route cannot preserve a negative prompt")
	}
	if request.Output.Width > 0 != (request.Output.Height > 0) {
		if request.Output.Width > 0 {
			return provider.UnsupportedCapability("output.width", "The selected custom Route requires width and height together")
		}
		return provider.UnsupportedCapability("output.height", "The selected custom Route requires width and height together")
	}
	if request.Output.Width > 0 && !profile.SupportsDimensions {
		return provider.UnsupportedCapability("output.width", "The selected custom Route cannot preserve exact output dimensions")
	}
	if request.Output.AspectRatio != "" {
		if _, _, ok := parseRatio(request.Output.AspectRatio); !ok {
			return provider.UnsupportedCapability("output.aspect_ratio", "The output aspect ratio is invalid")
		}
		if !profile.SupportsAspectRatio && (request.Output.Width == 0 || ratioForDimensions(request.Output.Width, request.Output.Height) != normalizedRatio(request.Output.AspectRatio)) {
			return provider.UnsupportedCapability("output.aspect_ratio", "The selected custom Route cannot preserve the requested aspect ratio")
		}
	}
	if request.Output.Quality != "" && !profile.SupportsQuality {
		return provider.UnsupportedCapability("output.quality", "The selected custom Route cannot preserve output quality")
	}
	if request.Output.DurationSeconds > 0 && !profile.SupportsDuration {
		return provider.UnsupportedCapability("output.duration_seconds", "The selected custom Route cannot preserve output duration")
	}
	names := make([]string, 0, len(request.ProviderOptions))
	for name := range request.ProviderOptions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rule, exists := profile.ProviderOptions[name]
		if !exists {
			return provider.UnsupportedCapability("provider_options."+name, "The selected custom Route does not allow this provider option")
		}
		if !validOption(request.ProviderOptions[name], rule) {
			return provider.UnsupportedCapability("provider_options."+name, "The provider option cannot be encoded by this custom Route")
		}
	}
	return provider.LosslessCapability()
}

func parseRatio(value string) (int, int, bool) {
	left, right, found := strings.Cut(strings.TrimSpace(value), ":")
	if !found || strings.Contains(right, ":") {
		return 0, 0, false
	}
	width, leftErr := strconv.Atoi(left)
	height, rightErr := strconv.Atoi(right)
	return width, height, leftErr == nil && rightErr == nil && width > 0 && height > 0
}

func normalizedRatio(value string) string {
	width, height, ok := parseRatio(value)
	if !ok {
		return ""
	}
	divisor := gcd(width, height)
	return strconv.Itoa(width/divisor) + ":" + strconv.Itoa(height/divisor)
}

func ratioForDimensions(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	divisor := gcd(width, height)
	return strconv.Itoa(width/divisor) + ":" + strconv.Itoa(height/divisor)
}

func gcd(left, right int) int {
	for right != 0 {
		left, right = right, left%right
	}
	return left
}

func validOption(raw json.RawMessage, rule OptionRule) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	switch rule.Kind {
	case OptionString:
		_, ok := value.(string)
		return ok
	case OptionBoolean:
		_, ok := value.(bool)
		return ok
	case OptionNumber:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		_, err := strconv.ParseFloat(number.String(), 64)
		return err == nil
	case OptionInteger:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		integer, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil || rule.HasMinimum && integer < rule.Minimum || rule.HasMaximum && integer > rule.Maximum {
			return false
		}
		return true
	default:
		return false
	}
}

// Executor is the provider.Executor implementation for one compiled custom
// JSON template. It keeps the same no-retry HTTP primitive and classified
// outcome contract as built-in adapters.
type Executor struct {
	template       *Template
	baseURL        string
	apiKey         string
	headers        http.Header
	http           *httpx.Client
	inputResolver  provider.InputResolver
	maxInputBytes  int64
	maxOutputBytes int64
}

type Config struct {
	Template       *Template
	BaseURL        string
	APIKey         string
	Headers        http.Header
	HTTP           *httpx.Client
	InputResolver  provider.InputResolver
	MaxInputBytes  int64
	MaxOutputBytes int64
}

func New(config Config) (*Executor, error) {
	if config.Template == nil {
		return nil, fmt.Errorf("custom Protocol Template is required")
	}
	if strings.TrimSpace(config.BaseURL) == "" {
		return nil, fmt.Errorf("custom Provider base URL is required")
	}
	if _, err := httpx.JoinURL(config.BaseURL, "/health"); err != nil {
		return nil, fmt.Errorf("custom Provider base URL: %w", err)
	}
	if config.MaxInputBytes == 0 {
		config.MaxInputBytes = 64 << 20
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = 64 << 20
	}
	if config.MaxInputBytes < 1 || config.MaxOutputBytes < 1 {
		return nil, fmt.Errorf("custom Provider byte limits must be positive")
	}
	if config.HTTP == nil {
		client, err := httpx.New(httpx.Config{MaxRequestBytes: config.MaxInputBytes, MaxResponseBytes: config.MaxOutputBytes, UserAgent: "media2api/custom-template"})
		if err != nil {
			return nil, err
		}
		config.HTTP = client
	}
	return &Executor{
		template:       config.Template,
		baseURL:        strings.TrimRight(strings.TrimSpace(config.BaseURL), "/"),
		apiKey:         strings.TrimSpace(config.APIKey),
		headers:        cloneHeader(config.Headers),
		http:           config.HTTP,
		inputResolver:  config.InputResolver,
		maxInputBytes:  config.MaxInputBytes,
		maxOutputBytes: config.MaxOutputBytes,
	}, nil
}

func (executor *Executor) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if executor == nil || executor.template == nil {
		return provider.UnsupportedCapability("provider.template", "No custom Protocol Template is configured")
	}
	return executor.template.PlanSubmission(snapshot)
}

func (executor *Executor) Submit(ctx context.Context, snapshot provider.ExecutionSnapshot) provider.Submission {
	if err := snapshot.Validate(); err != nil {
		return notSent(provider.FailureInvalidRequest, "invalid_snapshot", err)
	}
	decision := executor.PlanSubmission(snapshot.Capability())
	if err := decision.Validate(); err != nil {
		return notSent(provider.FailureInternal, "invalid_capability_decision", err)
	}
	if !decision.IsLossless() {
		return capabilityNotSent(*decision.Issue)
	}
	exchange, exchangeErr := executor.do(ctx, snapshot, executor.template.definition.Submit, nil, true)
	if exchangeErr != nil {
		return notSent(provider.FailureInternal, "http_request_invalid", exchangeErr)
	}
	if exchange.Err != nil {
		return executor.submitTransportOutcome(exchange)
	}
	return executor.submitResponseOutcome(exchange, snapshot, executor.template.definition.Submit.Response)
}

func (executor *Executor) Poll(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if err := operation.Validate(); err != nil {
		return pollAmbiguous("invalid_operation", err, provider.ExchangeRequestWriteStarted)
	}
	if executor == nil || executor.template == nil || executor.template.definition.Poll == nil {
		return pollAmbiguous("poll_not_configured", errors.New("custom template does not define polling"), provider.ExchangeRequestWriteStarted)
	}
	exchange, exchangeErr := executor.do(ctx, operation.Execution, *executor.template.definition.Poll, &operation.Remote, true)
	if exchangeErr != nil {
		return pollAmbiguous("http_request_invalid", exchangeErr, provider.ExchangeRequestWriteStarted)
	}
	if exchange.Err != nil {
		return pollAmbiguousWithExchange(transportCode(exchange), exchange.Err, exchange)
	}
	return executor.pollResponseOutcome(exchange, operation, executor.template.definition.Poll.Response)
}

func (executor *Executor) Cancel(ctx context.Context, operation provider.OperationContext) provider.Cancellation {
	if err := operation.Validate(); err != nil {
		return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{Class: provider.FailureInvalidRequest, Code: "invalid_operation", Message: safeMessage(err), Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite}}
	}
	if executor == nil || executor.template == nil || executor.template.definition.Cancel == nil {
		return provider.Cancellation{Disposition: provider.CancellationNotSupported}
	}
	exchange, exchangeErr := executor.do(ctx, operation.Execution, *executor.template.definition.Cancel, &operation.Remote, true)
	if exchangeErr != nil {
		return cancellationAmbiguous("http_request_invalid", exchangeErr)
	}
	if exchange.Err != nil {
		if exchange.Stage == provider.ExchangeBeforeRequestWrite {
			return provider.Cancellation{Disposition: provider.CancellationNotSent, Failure: &provider.Failure{Class: provider.FailureTransport, Code: transportCode(exchange), Message: "provider cancellation was not sent", Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: exchange.Stage}}
		}
		return cancellationAmbiguous(transportCode(exchange), exchange.Err)
	}
	if exchange.SuccessfulStatus() {
		return provider.Cancellation{Disposition: provider.CancellationConfirmed}
	}
	if exchange.StatusCode == http.StatusNotFound {
		return provider.Cancellation{Disposition: provider.CancellationTooLate}
	}
	if exchange.StatusCode == http.StatusMethodNotAllowed || exchange.StatusCode == http.StatusNotImplemented {
		return provider.Cancellation{Disposition: provider.CancellationNotSupported}
	}
	return cancellationAmbiguous("cancel_rejected", errors.New("provider did not confirm cancellation"))
}

func (executor *Executor) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if err := request.Validate(); err != nil {
		return provider.NewReviewRequired("invalid_reconciliation_request", err.Error())
	}
	if request.Remote == nil {
		return provider.NewReviewRequired("template_reconciliation_lookup_unavailable", "custom template requires a Remote Operation ID for reconciliation")
	}
	remote := *request.Remote
	if remote.ProviderRequestID == "" {
		remote.ProviderRequestID = request.ProviderRequestID
	}
	return provider.ReconciliationFromPoll(remote, executor.Poll(ctx, provider.OperationContext{Execution: request.Execution, Remote: remote}))
}

func (executor *Executor) do(ctx context.Context, snapshot provider.ExecutionSnapshot, operation Operation, remote *provider.RemoteOperation, includeBody bool) (httpx.Exchange, error) {
	method := strings.ToUpper(strings.TrimSpace(operation.Method))
	path := strings.TrimSpace(operation.Path)
	path = strings.ReplaceAll(path, "{model}", url.PathEscape(snapshot.UpstreamModelID))
	if remote != nil {
		path = strings.ReplaceAll(path, "{operation_id}", url.PathEscape(remote.ID))
	} else if strings.Contains(path, "{operation_id}") {
		return httpx.Exchange{}, errors.New("template operation requires a remote operation ID")
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, path)
	if err != nil {
		return httpx.Exchange{}, err
	}
	header := cloneTemplateHeaders(operation.Headers)
	for key, values := range executor.headers {
		if _, exists := header[http.CanonicalHeaderKey(key)]; !exists {
			header[http.CanonicalHeaderKey(key)] = append([]string(nil), values...)
		}
	}
	if executor.apiKey != "" && header.Get("Authorization") == "" && header.Get("x-api-key") == "" && header.Get("x-goog-api-key") == "" {
		header.Set("Authorization", "Bearer "+executor.apiKey)
	}
	if snapshot.ProviderIdempotencyKey != "" && header.Get("Idempotency-Key") == "" && method != http.MethodGet && method != http.MethodHead {
		header.Set("Idempotency-Key", snapshot.ProviderIdempotencyKey)
	}
	header.Set("Accept", "application/json")
	if remote == nil {
		snapshot.ProcessingPolicy.Request.ApplyHeaders(header)
	}
	request := httpx.Request{Method: method, URL: endpoint, Header: header}
	if includeBody && operation.Body.kind != valueInvalid {
		contextValue := newRenderContext(ctx, snapshot, executor, remote)
		value, include, renderErr := operation.Body.eval(contextValue)
		if renderErr != nil {
			return httpx.Exchange{}, renderErr
		}
		if !include {
			return httpx.Exchange{}, errors.New("template request body was omitted")
		}
		if remote == nil {
			object, ok := value.(map[string]any)
			if !ok && snapshot.ProcessingPolicy.Request.BodyEnabled {
				return httpx.Exchange{}, errors.New("request body rules require a JSON object")
			}
			if ok {
				value, renderErr = provider.ApplyRequestBody(snapshot, executor.template.definition.Protocol, object)
				if renderErr != nil {
					return httpx.Exchange{}, renderErr
				}
			}
		}
		encoded, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return httpx.Exchange{}, fmt.Errorf("encode template request body: %w", marshalErr)
		}
		if int64(len(encoded)) > executor.maxInputBytes {
			return httpx.Exchange{Stage: provider.ExchangeBeforeRequestWrite, Err: httpx.ErrRequestTooLarge}, nil
		}
		request.Body = bytes.NewReader(encoded)
		request.ContentLength = int64(len(encoded))
		header.Set("Content-Type", "application/json")
		request.Header = header
	}
	return executor.http.Do(ctx, request)
}

type renderContext struct {
	ctx       context.Context
	snapshot  provider.ExecutionSnapshot
	executor  *Executor
	remote    *provider.RemoteOperation
	current   *renderInput
	inputs    map[int]renderInput
	inputURLs map[int]string
	mask      *renderInput
	imageErr  error
}

type renderInput struct {
	role       string
	data       []byte
	url        string
	artifactID string
	mediaType  string
	filename   string
	sizeBytes  int64
}

func newRenderContext(ctx context.Context, snapshot provider.ExecutionSnapshot, executor *Executor, remote *provider.RemoteOperation) *renderContext {
	var remoteCopy *provider.RemoteOperation
	if remote != nil {
		copy := *remote
		remoteCopy = &copy
	}
	result := &renderContext{ctx: ctx, snapshot: snapshot, executor: executor, remote: remoteCopy, inputs: make(map[int]renderInput), inputURLs: make(map[int]string)}
	if executor != nil && executor.template != nil && executor.template.definition.ImageContract != "" {
		projected, err := executor.template.imageRequest(snapshot.Request)
		result.imageErr = err
		if err == nil {
			result.snapshot.Request = projected
			result.imageErr = result.validateImageReferenceTransport(executor.template.definition.Submit.Body)
		}
	}
	return result
}

func (value Value) eval(contextValue *renderContext) (any, bool, error) {
	if contextValue == nil {
		return nil, false, errors.New("template render context is nil")
	}
	if contextValue.imageErr != nil {
		return nil, false, contextValue.imageErr
	}
	switch value.kind {
	case valueLiteral:
		decoded, err := decodeJSONValue(value.literal)
		return decoded, true, err
	case valueEnum:
		resolved, exists, err := contextValue.resolve(value.ref)
		if err != nil {
			return nil, false, err
		}
		if !exists {
			if contextValue.mayOmitImageReference(value.ref) {
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("required enum reference %s is missing", value.ref)
		}
		mapped, err := value.enum.Apply(resolved)
		if err != nil && contextValue.mayOmitImageReference(value.ref) {
			return nil, false, nil
		}
		return mapped, true, err
	case valueRef:
		resolved, exists, err := contextValue.resolve(value.ref)
		if err == nil && !exists && strings.HasPrefix(value.ref, "image.") && !contextValue.mayOmitImageReference(value.ref) {
			err = fmt.Errorf("required image reference %s is missing", value.ref)
		}
		return resolved, exists, err
	case valueBase64:
		input, err := contextValue.resolveInput(value.base64Ref)
		if err != nil {
			return nil, false, err
		}
		return base64.StdEncoding.EncodeToString(input.data), true, nil
	case valueObject:
		result := make(map[string]any, len(value.object))
		for key, child := range value.object {
			resolved, include, err := child.eval(contextValue)
			if err != nil {
				return nil, false, fmt.Errorf("render field %q: %w", key, err)
			}
			if include {
				result[key] = resolved
			}
		}
		return result, true, nil
	case valueArray:
		result := make([]any, 0, len(value.array))
		for index, child := range value.array {
			resolved, include, err := child.eval(contextValue)
			if err != nil {
				return nil, false, fmt.Errorf("render array item %d: %w", index, err)
			}
			if include {
				result = append(result, resolved)
			}
		}
		return result, true, nil
	case valueForEach:
		if value.forEach == nil {
			return nil, false, errors.New("template for-each declaration is missing")
		}
		resolved, _, err := contextValue.resolve(value.forEach.path)
		if err != nil {
			return nil, false, err
		}
		inputs, ok := resolved.([]any)
		if !ok {
			return nil, false, errors.New("template for-each source is not an array")
		}
		if len(inputs) > maxArrayItems {
			return nil, false, errors.New("template for-each source exceeds the item limit")
		}
		result := make([]any, 0, len(inputs))
		for index := range inputs {
			var input renderInput
			var inputErr error
			if value.forEach.path == "image.inputs" {
				input, inputErr = contextValue.resolveImageInput(index, value.forEach.item)
			} else {
				input, inputErr = contextValue.resolveInput(fmt.Sprintf("input[%d]", index))
			}
			if inputErr != nil {
				return nil, false, inputErr
			}
			if value.forEach.path == "image.inputs" {
				bindingID := contextValue.snapshot.Request.ImageContract.Messages[0].Parts[index+1].BindingID
				for _, binding := range contextValue.snapshot.Request.ImageContract.Bindings {
					if binding.ID == bindingID {
						input.role = binding.Role
						break
					}
				}
			}
			previous := contextValue.current
			contextValue.current = &input
			item, include, itemErr := value.forEach.item.eval(contextValue)
			contextValue.current = previous
			if itemErr != nil {
				return nil, false, fmt.Errorf("render for-each item %d: %w", index, itemErr)
			}
			if include {
				result = append(result, item)
			}
		}
		return result, true, nil
	case valueMissingOptional:
		resolved, exists, err := contextValue.resolve(value.optional.ref)
		if err != nil || !exists || value.optional.kind != valueEnum {
			return resolved, exists, err
		}
		mapped, err := value.optional.enum.Apply(resolved)
		if err != nil && contextValue.mayOmitImageReference(value.optional.ref) {
			return nil, false, nil
		}
		return mapped, true, err
	case valueOptional:
		if value.optional == nil {
			return nil, false, errors.New("template optional value is missing")
		}
		resolved, include, err := value.optional.eval(contextValue)
		if err != nil {
			return nil, false, err
		}
		if !include || emptyValue(resolved) {
			return nil, false, nil
		}
		return resolved, true, nil
	default:
		return nil, false, errors.New("template value kind is invalid")
	}
}

func decodeJSONValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("template literal contains trailing JSON")
	}
	return value, nil
}

func emptyValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

func (contextValue *renderContext) resolve(reference string) (any, bool, error) {
	switch {
	case reference == "route.model":
		return contextValue.snapshot.UpstreamModelID, true, nil
	case strings.HasPrefix(reference, "image."):
		return contextValue.resolveImage(reference)
	case reference == "request.request_id":
		return contextValue.snapshot.Request.RequestID, true, nil
	case reference == "request.kind":
		return string(contextValue.snapshot.Request.Kind), true, nil
	case reference == "request.operation":
		return string(contextValue.snapshot.Request.Operation), true, nil
	case reference == "request.public_model_id":
		return contextValue.snapshot.Request.PublicModelID, true, nil
	case reference == "request.prompt":
		return contextValue.snapshot.Request.Prompt, true, nil
	case reference == "request.negative_prompt":
		return contextValue.snapshot.Request.NegativePrompt, true, nil
	case reference == "request.output.count":
		return contextValue.snapshot.Request.Output.Count, true, nil
	case reference == "request.output.width":
		return contextValue.snapshot.Request.Output.Width, true, nil
	case reference == "request.output.height":
		return contextValue.snapshot.Request.Output.Height, true, nil
	case reference == "request.output.aspect_ratio":
		return contextValue.snapshot.Request.Output.AspectRatio, true, nil
	case reference == "request.output.quality":
		return contextValue.snapshot.Request.Output.Quality, true, nil
	case reference == "request.output.duration_seconds":
		return contextValue.snapshot.Request.Output.DurationSeconds, true, nil
	case reference == "request.inputs":
		values := make([]any, len(contextValue.snapshot.Request.Inputs))
		for index, input := range contextValue.snapshot.Request.Inputs {
			values[index] = map[string]any{"artifact_id": input.ArtifactID}
		}
		return values, true, nil
	case reference == "request.mask.artifact_id":
		if contextValue.snapshot.Request.Mask == nil {
			return nil, false, nil
		}
		return contextValue.snapshot.Request.Mask.ArtifactID, true, nil
	case strings.HasPrefix(reference, "request.provider_options."):
		name := strings.TrimPrefix(reference, "request.provider_options.")
		raw, exists := contextValue.snapshot.Request.ProviderOptions[name]
		if !exists {
			return nil, false, nil
		}
		decoded, err := decodeJSONValue(raw)
		return decoded, true, err
	case strings.HasPrefix(reference, "input["):
		close := strings.IndexByte(reference, ']')
		if close < 0 {
			return nil, false, errors.New("input reference index is invalid")
		}
		index, err := strconv.Atoi(reference[len("input["):close])
		if err != nil || index < 0 || index >= len(contextValue.snapshot.Request.Inputs) {
			return nil, false, nil
		}
		suffix := strings.TrimPrefix(reference[close+1:], ".")
		if suffix == "artifact_id" {
			return contextValue.snapshot.Request.Inputs[index].ArtifactID, true, nil
		}
		input, inputErr := contextValue.resolveInput(fmt.Sprintf("input[%d]", index))
		if inputErr != nil {
			return nil, false, inputErr
		}
		return inputField(input, suffix)
	case reference == "input.artifact_id" || reference == "input.base64" || reference == "input.media_type" || reference == "input.filename" || reference == "input.size_bytes":
		if contextValue.current == nil {
			return nil, false, errors.New("input reference is only valid inside $for_each")
		}
		if reference == "input.base64" {
			return base64.StdEncoding.EncodeToString(contextValue.current.data), true, nil
		}
		return inputField(*contextValue.current, strings.TrimPrefix(reference, "input."))
	case strings.HasPrefix(reference, "mask."):
		if contextValue.snapshot.Request.Mask == nil {
			return nil, false, nil
		}
		if reference == "mask.artifact_id" {
			return contextValue.snapshot.Request.Mask.ArtifactID, true, nil
		}
		input, inputErr := contextValue.resolveInput("mask")
		if inputErr != nil {
			return nil, false, inputErr
		}
		return inputField(input, strings.TrimPrefix(reference, "mask."))
	case reference == "remote.id":
		return contextValue.snapshotRemoteValue("id")
	case reference == "remote.provider_request_id":
		return contextValue.snapshotRemoteValue("provider_request_id")
	default:
		return nil, false, fmt.Errorf("template reference %q is not allow-listed", reference)
	}
}

func (contextValue *renderContext) snapshotRemoteValue(field string) (any, bool, error) {
	// Remote values are supplied by the operation-specific context only when a
	// poll/cancel template is rendered. Submit templates cannot access them.
	if contextValue.remote == nil {
		return nil, false, nil
	}
	switch field {
	case "id":
		return contextValue.remote.ID, true, nil
	case "provider_request_id":
		return contextValue.remote.ProviderRequestID, contextValue.remote.ProviderRequestID != "", nil
	default:
		return nil, false, fmt.Errorf("template remote field %q is not allow-listed", field)
	}
}

func inputField(input renderInput, field string) (any, bool, error) {
	switch field {
	case "artifact_id":
		return input.artifactID, input.artifactID != "", nil
	case "base64":
		return base64.StdEncoding.EncodeToString(input.data), true, nil
	case "url":
		return input.url, input.url != "", nil
	case "media_type":
		return input.mediaType, input.mediaType != "", nil
	case "filename":
		return input.filename, input.filename != "", nil
	case "size_bytes":
		return input.sizeBytes, true, nil
	default:
		return nil, false, fmt.Errorf("template input field %q is not allow-listed", field)
	}
}

func (contextValue *renderContext) resolveInput(reference string) (renderInput, error) {
	if reference == "input" || reference == "current_input" {
		if contextValue.current == nil {
			return renderInput{}, errors.New("template input reference is only valid inside $for_each")
		}
		return *contextValue.current, nil
	}
	if contextValue.executor == nil || contextValue.executor.inputResolver == nil {
		return renderInput{}, ErrInputResolverUnavailable
	}
	if reference == "mask" {
		if contextValue.mask != nil {
			return *contextValue.mask, nil
		}
		if contextValue.snapshot.Request.Mask == nil {
			return renderInput{}, errors.New("template requested a missing mask")
		}
		input, err := contextValue.executor.inputResolver.Open(contextValue.ctx, contextValue.snapshot, *contextValue.snapshot.Request.Mask)
		if err != nil {
			return renderInput{}, fmt.Errorf("open template mask: %w", err)
		}
		if input.Reader == nil {
			return renderInput{}, errors.New("template mask input has no reader")
		}
		defer func() { _ = input.Reader.Close() }()
		loaded, err := readBoundedInput(input, contextValue.executor.maxInputBytes)
		if err != nil {
			return renderInput{}, err
		}
		loaded.artifactID = contextValue.snapshot.Request.Mask.ArtifactID
		contextValue.mask = &loaded
		return loaded, nil
	}
	if !strings.HasPrefix(reference, "input[") || !strings.HasSuffix(reference, "]") {
		return renderInput{}, fmt.Errorf("template input reference %q is invalid", reference)
	}
	index, err := strconv.Atoi(reference[len("input[") : len(reference)-1])
	if err != nil || index < 0 || index >= len(contextValue.snapshot.Request.Inputs) {
		return renderInput{}, fmt.Errorf("template input index %q is invalid", reference)
	}
	if loaded, exists := contextValue.inputs[index]; exists {
		return loaded, nil
	}
	input, err := contextValue.executor.inputResolver.Open(contextValue.ctx, contextValue.snapshot, contextValue.snapshot.Request.Inputs[index])
	if err != nil {
		return renderInput{}, fmt.Errorf("open template input %d: %w", index, err)
	}
	if input.Reader == nil {
		return renderInput{}, fmt.Errorf("template input %d has no reader", index)
	}
	defer func() { _ = input.Reader.Close() }()
	loaded, err := readBoundedInput(input, contextValue.executor.maxInputBytes)
	if err != nil {
		return renderInput{}, fmt.Errorf("read template input %d: %w", index, err)
	}
	if contextValue.executor.template.definition.ImageContract != "" && loaded.mediaType != contextValue.snapshot.Request.Inputs[index].MediaType {
		return renderInput{}, fmt.Errorf("template input %d media type differs from the image contract", index)
	}
	loaded.artifactID = contextValue.snapshot.Request.Inputs[index].ArtifactID
	contextValue.inputs[index] = loaded
	return loaded, nil
}

func readBoundedInput(input provider.Input, limit int64) (renderInput, error) {
	if input.Reader == nil {
		return renderInput{}, errors.New("template input has no reader")
	}
	if input.SizeBytes > limit {
		return renderInput{}, httpx.ErrRequestTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(input.Reader, limit+1))
	if err != nil {
		return renderInput{}, err
	}
	if int64(len(data)) > limit {
		return renderInput{}, httpx.ErrRequestTooLarge
	}
	return renderInput{data: data, mediaType: input.MediaType, filename: input.Filename, sizeBytes: int64(len(data))}, nil
}

func cloneHeader(source http.Header) http.Header {
	if source == nil {
		return make(http.Header)
	}
	return source.Clone()
}

func cloneTemplateHeaders(source map[string]string) http.Header {
	header := make(http.Header, len(source))
	for name, value := range source {
		header.Set(strings.TrimSpace(name), value)
	}
	return header
}

func capabilityNotSent(issue provider.CapabilityIssue) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{Class: provider.FailureInvalidRequest, Code: issue.Code, Param: issue.Param, Message: issue.Message, Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite}}
}

func (executor *Executor) submitTransportOutcome(exchange httpx.Exchange) provider.Submission {
	if exchange.Stage == provider.ExchangeBeforeRequestWrite && !exchange.BodyLimited {
		return notSent(provider.FailureTransport, transportCode(exchange), exchange.Err)
	}
	return ambiguousSubmission(transportCode(exchange), exchange.Err, exchange)
}

func (executor *Executor) submitResponseOutcome(exchange httpx.Exchange, snapshot provider.ExecutionSnapshot, mapping ResponseMapping) provider.Submission {
	if !exchange.SuccessfulStatus() {
		failure := httpFailure(exchange, "submit")
		if failure.Retry == provider.RetryReconcile {
			return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: failure}
		}
		return provider.Submission{Disposition: provider.SubmissionRejected, Failure: failure}
	}
	root, err := decodeResponseDocument(exchange.Body)
	if err != nil {
		return ambiguousSubmission("invalid_success_response", err, exchange)
	}
	if mapping.Error != nil && responseHasError(root, *mapping.Error) {
		failure := responseFailure(root, mapping, exchange, "submit")
		failure.Retry = provider.RetryReconcile
		return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: failure}
	}
	if exchange.StatusCode == http.StatusAccepted {
		remoteID, _ := responseString(root, mapping.RemoteIDPath)
		if remoteID != "" {
			return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: remoteID, ProviderRequestID: exchange.RequestID}}
		}
		return ambiguousSubmission("accepted_without_task", errors.New("provider accepted request without task identity"), exchange)
	}
	if completion, completed, completionErr := executor.completion(root, snapshot, mapping); completed {
		if completionErr != nil {
			return ambiguousSubmission("invalid_success_output", completionErr, exchange)
		}
		if completion.ProviderRequestID == "" {
			completion.ProviderRequestID = exchange.RequestID
		}
		return provider.Submission{Disposition: provider.SubmissionCompleted, Completion: completion}
	}
	remoteID, _ := responseString(root, mapping.RemoteIDPath)
	status, _ := responseString(root, mapping.StatusPath)
	if remoteID != "" && (status == "" || containsStatus(mapping.PendingStatuses, status)) {
		requestID, _ := responseString(root, mapping.ProviderRequestIDPath)
		return provider.Submission{Disposition: provider.SubmissionAccepted, Remote: &provider.RemoteOperation{ID: remoteID, ProviderRequestID: firstNonEmpty(exchange.RequestID, requestID)}}
	}
	return ambiguousSubmission("missing_template_outcome", errors.New("custom provider response contained neither outputs nor a pending operation"), exchange)
}

func (executor *Executor) pollResponseOutcome(exchange httpx.Exchange, operation provider.OperationContext, mapping ResponseMapping) provider.PollResult {
	if !exchange.SuccessfulStatus() {
		failure := httpFailure(exchange, "poll")
		if exchange.StatusCode >= 500 || exchange.StatusCode == http.StatusNotFound || exchange.StatusCode == http.StatusTooManyRequests {
			failure.Retry = provider.RetryReconcile
			failure.Liability = provider.LiabilityPossible
			return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: failure, RetryAfter: exchange.RetryAfter}
		}
		failure.Retry = provider.RetryNone
		return provider.PollResult{Disposition: provider.PollFailed, Failure: failure}
	}
	root, err := decodeResponseDocument(exchange.Body)
	if err != nil {
		return pollAmbiguousWithExchange("invalid_poll_response", err, exchange)
	}
	status, _ := responseString(root, mapping.StatusPath)
	if containsStatus(mapping.FailedStatuses, status) || responseHasError(root, dereferenceError(mapping.Error)) {
		return provider.PollResult{Disposition: provider.PollFailed, Failure: responseFailure(root, mapping, exchange, "poll")}
	}
	if exchange.StatusCode == http.StatusAccepted {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: exchange.RetryAfter}
	}
	if completion, completed, completionErr := executor.completion(root, operation.Execution, mapping); completed {
		if completionErr != nil {
			return pollAmbiguousWithExchange("invalid_poll_output", completionErr, exchange)
		}
		if completion.ProviderRequestID == "" {
			completion.ProviderRequestID = firstNonEmpty(exchange.RequestID, operation.Remote.ProviderRequestID)
		}
		return provider.PollResult{Disposition: provider.PollCompleted, Completion: completion}
	}
	if containsStatus(mapping.PendingStatuses, status) || status == "" {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: exchange.RetryAfter}
	}

	return pollAmbiguousWithExchange("unknown_template_status", errors.New("custom provider returned an unknown task status"), exchange)
}

func (executor *Executor) completion(root any, snapshot provider.ExecutionSnapshot, mapping ResponseMapping) (*provider.Completion, bool, error) {
	var target *media.ImageTargetEvidence
	var warnings []string
	if executor.template.definition.ImageContract != "" {
		projected, omissions, err := executor.template.imageRequestWithOmissions(snapshot.Request)
		if err != nil {
			return nil, true, err
		}
		if snapshot.Request.ImageCodecRevision == media.ImageCodecRevision {
			target = media.CloneImageTargetEvidence(&media.ImageTargetEvidence{CodecRevision: snapshot.Request.ImageCodecRevision, TemplateRevision: snapshot.TemplateRevision, Output: projected.ImageContract.Output})
			for _, omission := range omissions {
				warnings = append(warnings, "省略 "+omission.Path+"："+omission.Reason)
			}
		}
		snapshot.Request = projected
	}
	return executor.outputCompletion(root, snapshot, mapping, target, warnings)
}

// outputCompletion is shared by live executions and response-only previews.
// Projection evidence is supplied only by a live request; parsing outputs does
// not require inventing a request or evaluating an upstream body.
func (executor *Executor) outputCompletion(root any, snapshot provider.ExecutionSnapshot, mapping ResponseMapping, target *media.ImageTargetEvidence, warnings []string) (*provider.Completion, bool, error) {
	if mapping.Outputs == nil {
		return nil, false, nil
	}
	items, err := lookupPath(root, mapping.Outputs.ItemsPath)
	if err != nil || len(items) == 0 {
		return nil, false, nil
	}
	// A collection path such as "data" resolves to one JSON array value in
	// the generic path walker. Expand that terminal array for output mapping;
	// wildcard paths (for example "data[*]") are already expanded.
	if len(items) == 1 {
		if collection, ok := items[0].([]any); ok {
			items = collection
		}
	}
	bounded := target == nil || target.Output.Count.Mode != "auto"
	if len(items) > maxOutputItems || bounded && snapshot.Request.Output.Count > 0 && len(items) > snapshot.Request.Output.Count {
		return nil, true, errors.New("custom provider returned too many outputs")
	}
	outputs := make([]provider.OutputSource, 0, len(items))
	for index, item := range items {
		dataValue := item
		if mapping.Outputs.DataPath != "" {
			values, pathErr := lookupPath(item, mapping.Outputs.DataPath)
			if pathErr != nil || len(values) != 1 {
				closeOutputs(outputs)
				return nil, true, fmt.Errorf("output %d data path is missing", index)
			}
			dataValue = values[0]
		}
		encoded, ok := dataValue.(string)
		if !ok || strings.TrimSpace(encoded) == "" {
			closeOutputs(outputs)
			return nil, true, fmt.Errorf("output %d data is not a non-empty string", index)
		}
		mediaType := defaultMediaType(snapshot.Request.Kind)
		if mapping.Outputs.MediaTypePath != "" {
			if values, pathErr := lookupPath(item, mapping.Outputs.MediaTypePath); pathErr == nil && len(values) == 1 {
				if text, textOK := values[0].(string); textOK && strings.TrimSpace(text) != "" {
					mediaType = strings.TrimSpace(text)
				}
			}
		}
		var output provider.OutputSource
		switch strings.ToLower(strings.TrimSpace(mapping.Outputs.Encoding)) {
		case "base64":
			decoded, decodeErr := decodeBase64(encoded, executor.maxOutputBytes)
			if decodeErr != nil {
				closeOutputs(outputs)
				return nil, true, fmt.Errorf("output %d: %w", index, decodeErr)
			}
			output = provider.OutputSource{Kind: provider.OutputSourceInline, MediaType: mediaType, Inline: io.NopCloser(bytes.NewReader(decoded))}
		case "url":
			if err := validateOutputURL(encoded); err != nil {
				closeOutputs(outputs)
				return nil, true, fmt.Errorf("output %d: %w", index, err)
			}
			output = provider.OutputSource{Kind: provider.OutputSourceRemoteURL, MediaType: mediaType, URL: strings.TrimSpace(encoded)}
		}
		outputs = append(outputs, output)
	}
	requestID, _ := responseString(root, mapping.ProviderRequestIDPath)
	usage := media.Usage{}
	var tokenUsage *media.TokenUsage
	if mapping.Usage != nil {
		usage.InputUnits = responseInt64(root, mapping.Usage.InputPath)
		usage.OutputUnits = responseInt64(root, mapping.Usage.OutputPath)
	}
	if mapping.TokenUsage != nil {
		tokenUsage = &media.TokenUsage{
			InputTokens:  responseTokenCount(root, mapping.TokenUsage.InputPath),
			OutputTokens: responseTokenCount(root, mapping.TokenUsage.OutputPath),
			TotalTokens:  responseTokenCount(root, mapping.TokenUsage.TotalPath),
		}
		if tokenUsage.InputTokens == nil && tokenUsage.OutputTokens == nil && tokenUsage.TotalTokens == nil {
			tokenUsage = nil
		}
	}
	unit := "image"
	if mapping.Usage != nil && mapping.Usage.Unit != "" {
		unit = mapping.Usage.Unit
	} else if snapshot.Request.Kind == media.KindVideo {
		unit = "video"
	}
	revisedPrompt, _ := responseString(root, mapping.RevisedPromptPath)
	return &provider.Completion{Outputs: outputs, RevisedPrompt: provider.RedactResponseText(revisedPrompt), ProviderRequestID: requestID, Usage: usage, TokenUsage: tokenUsage, UsageMeasurements: []media.UsageMeasurement{{Unit: unit, Quantity: int64(len(outputs))}}, Warnings: warnings, ImageTarget: target}, true, nil
}

func decodeResponseDocument(body []byte) (any, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errors.New("empty provider response")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("provider response is not valid JSON")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, errors.New("provider response contains trailing JSON")
	}
	return value, nil
}

func lookupPath(root any, pathValue string) ([]any, error) {
	if pathValue == "" {
		return []any{root}, nil
	}
	current := []any{root}
	for _, segment := range strings.Split(pathValue, ".") {
		name := segment
		index := ""
		if open := strings.IndexByte(segment, '['); open >= 0 {
			if !strings.HasSuffix(segment, "]") {
				return nil, errors.New("invalid response path array segment")
			}
			name = segment[:open]
			index = segment[open+1 : len(segment)-1]
		}
		next := make([]any, 0, len(current))
		for _, value := range current {
			if name != "" {
				object, ok := value.(map[string]any)
				if !ok {
					continue
				}
				value, ok = object[name]
				if !ok {
					continue
				}
			}
			if index == "" {
				next = append(next, value)
				continue
			}
			array, ok := value.([]any)
			if !ok {
				continue
			}
			if index == "*" {
				if len(array) > maxArrayItems {
					return nil, errors.New("response array exceeds the item limit")
				}
				next = append(next, array...)
				continue
			}
			position, err := strconv.Atoi(index)
			if err != nil || position < 0 || position >= len(array) {
				continue
			}
			next = append(next, array[position])
		}
		current = next
		if len(current) == 0 {
			break
		}
	}
	return current, nil
}

func responseString(root any, pathValue string) (string, bool) {
	if pathValue == "" {
		return "", false
	}
	values, err := lookupPath(root, pathValue)
	if err != nil || len(values) != 1 {
		return "", false
	}
	value, ok := values[0].(string)
	return strings.TrimSpace(value), ok
}

func responseInt64(root any, pathValue string) int64 {
	value, ok := responseString(root, pathValue)
	if ok {
		parsed, _ := strconv.ParseInt(value, 10, 64)
		return maxInt64(parsed, 0)
	}
	values, err := lookupPath(root, pathValue)
	if err != nil || len(values) != 1 {
		return 0
	}
	switch typed := values[0].(type) {
	case json.Number:
		parsed, _ := strconv.ParseInt(typed.String(), 10, 64)
		return maxInt64(parsed, 0)
	case float64:
		if typed < 0 || typed > math.MaxInt64 {
			return 0
		}
		return int64(typed)
	default:
		return 0
	}
}

func responseTokenCount(root any, pathValue string) *int64 {
	if pathValue == "" {
		return nil
	}
	values, err := lookupPath(root, pathValue)
	if err != nil || len(values) != 1 {
		return nil
	}
	var value int64
	switch typed := values[0].(type) {
	case json.Number:
		parsed, parseErr := strconv.ParseInt(typed.String(), 10, 64)
		if parseErr != nil {
			return nil
		}
		value = parsed
	case float64:
		if typed < 0 || typed > math.MaxInt64 || math.Trunc(typed) != typed {
			return nil
		}
		value = int64(typed)
	default:
		return nil
	}
	if value < 0 {
		return nil
	}
	return &value
}

func containsStatus(statuses []string, value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	for _, status := range statuses {
		if strings.ToLower(strings.TrimSpace(status)) == value {
			return true
		}
	}
	return false
}

func responseHasError(root any, mapping ErrorMapping) bool {
	if mapping.CodePath == "" && mapping.MessagePath == "" {
		return false
	}
	code, codeOK := responseString(root, mapping.CodePath)
	message, messageOK := responseString(root, mapping.MessagePath)
	return codeOK && code != "" || messageOK && message != ""
}

func dereferenceError(mapping *ErrorMapping) ErrorMapping {
	if mapping == nil {
		return ErrorMapping{}
	}
	return *mapping
}

func responseFailure(root any, mapping ResponseMapping, exchange httpx.Exchange, operation string) *provider.Failure {
	code := fmt.Sprintf("%s_provider_error", operation)
	message := "custom provider returned an error"
	param := ""
	if mapping.Error != nil {
		if value, ok := responseString(root, mapping.Error.CodePath); ok && value != "" {
			code = value
		}
		if value, ok := responseString(root, mapping.Error.MessagePath); ok && value != "" {
			if safe := exchange.SafeErrorMessage(value); safe != "" {
				message = safe
			}
		}
		if value, ok := responseString(root, mapping.Error.ParamPath); ok {
			param = value
		}
	}
	return exchange.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: code, Param: param, Message: message, PublicStatus: http.StatusBadGateway, PublicMessage: message, Retry: provider.RetryNone, Liability: provider.LiabilityConfirmed, Stage: exchange.Stage, ExchangeID: exchange.RequestID})
}

func httpFailure(exchange httpx.Exchange, operation string) *provider.Failure {
	return exchange.HTTPFailure(operation)
}

func ambiguousSubmission(code string, cause error, exchange httpx.Exchange) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionAmbiguous, Failure: exchange.DecorateFailure(&provider.Failure{Class: provider.FailureProvider, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile, RetryAfter: exchange.RetryAfter, Liability: provider.LiabilityPossible, Stage: nonBeforeStage(exchange.Stage), ExchangeID: exchange.RequestID})}
}

func notSent(class provider.FailureClass, code string, cause error) provider.Submission {
	return provider.Submission{Disposition: provider.SubmissionNotSent, Failure: &provider.Failure{Class: class, Code: code, Message: safeMessage(cause), Retry: provider.RetrySameAttempt, Liability: provider.LiabilityNone, Stage: provider.ExchangeBeforeRequestWrite}}
}

func pollAmbiguous(code string, cause error, stage provider.ExchangeStage) provider.PollResult {
	return provider.PollResult{Disposition: provider.PollAmbiguous, Failure: &provider.Failure{Class: provider.FailureInternal, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: nonBeforeStage(stage)}}
}

func pollAmbiguousWithExchange(code string, cause error, exchange httpx.Exchange) provider.PollResult {
	result := pollAmbiguous(code, cause, exchange.Stage)
	result.RetryAfter = exchange.RetryAfter
	result.Failure.ExchangeID = exchange.RequestID
	result.Failure = exchange.DecorateFailure(result.Failure)
	return result
}

func cancellationAmbiguous(code string, cause error) provider.Cancellation {
	return provider.Cancellation{Disposition: provider.CancellationAmbiguous, Failure: &provider.Failure{Class: provider.FailureTransport, Code: code, Message: safeMessage(cause), Retry: provider.RetryReconcile, Liability: provider.LiabilityPossible, Stage: provider.ExchangeRequestWriteStarted}}
}

func transportCode(exchange httpx.Exchange) string {
	if errors.Is(exchange.Err, httpx.ErrRequestTooLarge) {
		return "request_too_large"
	}
	if errors.Is(exchange.Err, httpx.ErrResponseTooLarge) {
		return "response_too_large"
	}
	if errors.Is(exchange.Err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(exchange.Err, context.Canceled) {
		return "canceled"
	}
	if exchange.Redirected {
		return "redirect_rejected"
	}
	return "transport_failed"
}

func safeMessage(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) {
		return "provider exchange canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "provider exchange timed out"
	}
	return "provider request could not be completed"
}

func nonBeforeStage(stage provider.ExchangeStage) provider.ExchangeStage {
	if stage == provider.ExchangeBeforeRequestWrite {
		return provider.ExchangeRequestWriteStarted
	}
	return stage
}

func decodeBase64(value string, maxBytes int64) ([]byte, error) {
	value = strings.TrimSpace(value)
	if prefix := strings.Index(value, ","); strings.HasPrefix(strings.ToLower(value), "data:") && prefix >= 0 {
		value = value[prefix+1:]
	}
	decodedLen := base64.StdEncoding.DecodedLen(len(value))
	if int64(decodedLen) > maxBytes {
		return nil, httpx.ErrResponseTooLarge
	}
	decoded := make([]byte, decodedLen)
	count, err := base64.StdEncoding.Decode(decoded, []byte(value))
	if err != nil {
		rawLen := base64.RawStdEncoding.DecodedLen(len(value))
		if int64(rawLen) > maxBytes {
			return nil, httpx.ErrResponseTooLarge
		}
		decoded = make([]byte, rawLen)
		count, err = base64.RawStdEncoding.Decode(decoded, []byte(value))
		if err != nil {
			return nil, errors.New("provider output is not valid Base64")
		}
	}
	return decoded[:count], nil
}

func validateOutputURL(value string) error {
	if !media.ValidDirectImageURL(strings.TrimSpace(value)) {
		return errors.New("provider output URL is invalid")
	}
	return nil
}

func defaultMediaType(kind media.Kind) string {
	if kind == media.KindVideo {
		return defaultVideoMIME
	}
	return defaultImageMIME
}

func closeOutputs(outputs []provider.OutputSource) {
	for _, output := range outputs {
		if output.Inline != nil {
			_ = output.Inline.Close()
		}
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func maxInt64(value, minimum int64) int64 {
	if value < minimum {
		return minimum
	}
	return value
}

var _ provider.Executor = (*Executor)(nil)
var _ provider.EvidenceReconciler = (*Executor)(nil)
var _ provider.CapabilityPlanner = (*Template)(nil)
