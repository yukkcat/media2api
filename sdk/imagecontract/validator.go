package imagecontract

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// MaxDocumentBytes is the default wire-document and extension-schema budget.
	// Hosts with a different admission budget use DecodeRequestBounded or
	// DecodeResultBounded. Typed validation does not reapply this wire limit.
	MaxDocumentBytes = 1 << 20
	maxJSONDepth     = 64
	schemaID         = "https://media2api.local/schemas/image/0.1.0-draft.1"
)

//go:embed image.schema.json
var schemaJSON []byte

// SchemaJSON returns an independent copy of the self-contained wire schema.
// Its request/result entrypoints are #/$defs/request and #/$defs/result.
func SchemaJSON() []byte { return bytes.Clone(schemaJSON) }

type ExtensionDefinition struct {
	Namespace string          `json:"namespace"`
	Version   string          `json:"version"`
	Schema    json.RawMessage `json:"schema"`
}

type extensionKey struct{ namespace, version string }

// Validator is an immutable extension-registry snapshot. Construct one per
// published configuration revision and reuse it for concurrent reads. It has
// no provider I/O, default injection, asset resolution, or mapping behavior.
type Validator struct {
	request    *jsonschema.Schema
	result     *jsonschema.Schema
	extensions map[extensionKey]*jsonschema.Schema
}

type denyLoader struct{}

func (denyLoader) Load(_ string) (any, error) {
	return nil, fmt.Errorf("external schema loading is disabled; use local fragment references")
}

type coreSchemas struct {
	request, result, extension *jsonschema.Schema
	err                        error
}

var loadCore = sync.OnceValue(func() coreSchemas {
	doc, err := decodeJSONBounded(schemaJSON, MaxDocumentBytes)
	if err != nil {
		return coreSchemas{err: err}
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(denyLoader{})
	if err := c.AddResource(schemaID, doc); err != nil {
		return coreSchemas{err: err}
	}
	var result coreSchemas
	for name, destination := range map[string]**jsonschema.Schema{
		"request": &result.request, "result": &result.result, "extension": &result.extension,
	} {
		*destination, err = c.Compile(schemaID + "#/$defs/" + name)
		if err != nil {
			return coreSchemas{err: err}
		}
	}
	return result
})

// NewValidator compiles only supplied schemas. It rejects duplicate extension
// versions and any reference that would load the filesystem or network. A
// registered schema validates data; an adapter must separately consume it.
func NewValidator(definitions []ExtensionDefinition) (*Validator, error) {
	core := loadCore()
	if core.err != nil {
		return nil, fmt.Errorf("image schema: %w", core.err)
	}
	v := &Validator{request: core.request, result: core.result, extensions: make(map[extensionKey]*jsonschema.Schema)}
	for _, definition := range definitions {
		if err := core.extension.Validate(map[string]any{
			"namespace": definition.Namespace, "version": definition.Version, "value": nil,
		}); err != nil {
			return nil, fmt.Errorf("extension identity: %w", err)
		}
		key := extensionKey{definition.Namespace, definition.Version}
		if _, exists := v.extensions[key]; exists {
			return nil, fmt.Errorf("duplicate extension %s@%s", key.namespace, key.version)
		}
		doc, err := decodeJSONBounded(definition.Schema, MaxDocumentBytes)
		if err != nil {
			return nil, fmt.Errorf("extension %s@%s schema: %w", key.namespace, key.version, err)
		}
		c := jsonschema.NewCompiler()
		c.DefaultDraft(jsonschema.Draft2020)
		c.UseLoader(denyLoader{})
		location := "https://media2api.local/extensions/" + key.namespace + "/" + key.version
		if err := c.AddResource(location, doc); err != nil {
			return nil, fmt.Errorf("extension %s@%s: %w", key.namespace, key.version, err)
		}
		sch, err := c.Compile(location)
		if err != nil {
			return nil, fmt.Errorf("extension %s@%s: %w", key.namespace, key.version, err)
		}
		v.extensions[key] = sch
	}
	return v, nil
}

// DecodeRequest validates JSON before converting it to Go types. Call this at
// JSON boundaries: unmarshalling straight into Request would erase null and
// unknown fields before validation can detect them.
func (v *Validator) DecodeRequest(raw []byte) (Request, error) {
	return v.DecodeRequestBounded(raw, MaxDocumentBytes)
}

// DecodeRequestBounded validates a wire request using the host's admission
// budget. The budget must be positive and includes all extension values.
func (v *Validator) DecodeRequestBounded(raw []byte, maxBytes int) (Request, error) {
	if err := checkDocumentBudget(raw, maxBytes); err != nil {
		return Request{}, err
	}
	return v.decodeRequest(raw)
}

func (v *Validator) decodeRequest(raw []byte) (Request, error) {
	var request Request
	if v == nil || v.request == nil {
		return request, fmt.Errorf("image validator must be constructed with NewValidator")
	}
	doc, err := decodeJSON(raw)
	if err != nil {
		return request, err
	}
	if err := v.request.Validate(doc); err != nil {
		return request, fmt.Errorf("image request schema: %w", err)
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return Request{}, fmt.Errorf("image request decoding: %w", err)
	}
	if err := v.checkRequest(request, doc); err != nil {
		return Request{}, err
	}
	return request, nil
}

func (v *Validator) DecodeResult(raw []byte) (Result, error) {
	return v.DecodeResultBounded(raw, MaxDocumentBytes)
}

// DecodeResultBounded validates a wire result using the host's response budget.
func (v *Validator) DecodeResultBounded(raw []byte, maxBytes int) (Result, error) {
	if err := checkDocumentBudget(raw, maxBytes); err != nil {
		return Result{}, err
	}
	return v.decodeResult(raw)
}

func (v *Validator) decodeResult(raw []byte) (Result, error) {
	var result Result
	if v == nil || v.result == nil {
		return result, fmt.Errorf("image validator must be constructed with NewValidator")
	}
	doc, err := decodeJSON(raw)
	if err != nil {
		return result, err
	}
	if err := v.result.Validate(doc); err != nil {
		return result, fmt.Errorf("image result schema: %w", err)
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return Result{}, fmt.Errorf("image result decoding: %w", err)
	}
	if err := v.checkResult(result); err != nil {
		return Result{}, err
	}
	return result, nil
}

// ValidateRequest validates an already admitted in-memory request. Wire readers
// and mapping evaluators enforce their own byte budgets before this step.
func (v *Validator) ValidateRequest(request Request) error {
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	_, err = v.decodeRequest(raw)
	return err
}

// ValidateResult validates an already admitted in-memory result without applying
// a second wire limit after native metadata has been projected into extensions.
func (v *Validator) ValidateResult(result Result) error {
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = v.decodeResult(raw)
	return err
}

func (v *Validator) checkExtensions(extensions []Extension, path string) error {
	seen := make(map[string]bool)
	for i, extension := range extensions {
		location := fmt.Sprintf("%s/%d", path, i)
		if seen[extension.Namespace] {
			return invalid(location, "duplicate extension namespace within this attachment")
		}
		seen[extension.Namespace] = true
		if err := v.checkExtension(extension, location); err != nil {
			return err
		}
	}
	return nil
}

func (v *Validator) checkExtension(extension Extension, path string) error {
	key := extensionKey{extension.Namespace, extension.Version}
	sch, exists := v.extensions[key]
	if !exists {
		return invalid(path, "unregistered extension "+key.namespace+"@"+key.version)
	}
	doc, err := decodeJSON(extension.Value)
	if err != nil {
		return fmt.Errorf("%s/value: %w", path, err)
	}
	if err := sch.Validate(doc); err != nil {
		return fmt.Errorf("%s/value: %w", path, err)
	}
	return nil
}

func invalid(path, message string) error { return fmt.Errorf("%s: %s", path, message) }

func checkDocumentBudget(raw []byte, maxBytes int) error {
	if maxBytes <= 0 {
		return fmt.Errorf("image metadata byte budget must be positive")
	}
	if len(raw) > maxBytes {
		return fmt.Errorf("image metadata exceeds %d bytes", maxBytes)
	}
	return nil
}

func decodeJSONBounded(raw []byte, maxBytes int) (any, error) {
	if err := checkDocumentBudget(raw, maxBytes); err != nil {
		return nil, err
	}
	return decodeJSON(raw)
}

// decodeJSON rejects ambiguous duplicate keys, trailing documents and excessive
// nesting, while preserving extension numbers exactly as json.Number.
func decodeJSON(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("image metadata is not valid UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	value, err := decodeValue(d, 0)
	if err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("invalid data after JSON value")
	}
	return value, nil
}

func decodeValue(d *json.Decoder, depth int) (any, error) {
	if depth > maxJSONDepth {
		return nil, fmt.Errorf("JSON nesting exceeds %d", maxJSONDepth)
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for d.More() {
			token, err := d.Token()
			if err != nil {
				return nil, err
			}
			key, ok := token.(string)
			if !ok {
				return nil, fmt.Errorf("expected object key")
			}
			if _, exists := object[key]; exists {
				return nil, fmt.Errorf("duplicate JSON key %q", key)
			}
			value, err := decodeValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		if _, err := d.Token(); err != nil {
			return nil, err
		}
		return object, nil
	case json.Delim('['):
		array := make([]any, 0)
		for d.More() {
			value, err := decodeValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, value)
		}
		if _, err := d.Token(); err != nil {
			return nil, err
		}
		return array, nil
	default:
		if _, ok := token.(json.Delim); ok {
			return nil, fmt.Errorf("unexpected JSON delimiter")
		}
		if text, ok := token.(string); ok && strings.IndexByte(text, 0) >= 0 {
			return nil, fmt.Errorf("NUL is not allowed in image metadata strings")
		}
		return token, nil
	}
}
