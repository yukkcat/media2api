package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const DocumentationSchemaVersionV1 = "v1"
const MaxDocumentationBytes = 128 * 1024

// Documentation is display-only, declarative metadata. It grants no runtime
// capabilities and contains neither executable templates nor host handles.
type Documentation struct {
	SchemaVersion   string         `json:"schema_version"`
	GenerateExample string         `json:"generate_example,omitempty"`
	Summary         string         `json:"summary"`
	Audience        string         `json:"audience"`
	GuideMarkdown   string         `json:"guide_markdown,omitempty"`
	Overview        []DocField     `json:"overview"`
	Models          []DocModel     `json:"models"`
	Operations      []DocOperation `json:"operations"`
	Examples        []DocExample   `json:"examples"`
	Links           []DocLink      `json:"links,omitempty"`
}

type DocField struct {
	Name   string   `json:"name"`
	Value  string   `json:"value"`
	Models []string `json:"models,omitempty"`
}

type DocLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

type DocModel struct {
	ID       string            `json:"id"`
	Label    string            `json:"label"`
	Facts    map[string]string `json:"facts,omitempty"`
	Controls []DocControl      `json:"controls"`
	Notes    []string          `json:"notes,omitempty"`
}

type DocControl struct {
	ID           string                       `json:"id"`
	Label        string                       `json:"label"`
	Default      string                       `json:"default"`
	Options      []DocOption                  `json:"options"`
	Disabled     bool                         `json:"disabled,omitempty"`
	Dimensions   bool                         `json:"dimensions,omitempty"`
	SizeRules    *DocSizeRules                `json:"size_rules,omitempty"`
	Help         string                       `json:"help,omitempty"`
	DependsOn    string                       `json:"depends_on,omitempty"`
	OptionLabels map[string]map[string]string `json:"option_labels,omitempty"`
}

type DocOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Group string `json:"group,omitempty"`
}

type DocSizeRules struct {
	Multiple                int     `json:"multiple"`
	MaxEdge                 int     `json:"max_edge"`
	MinPixels               int     `json:"min_pixels"`
	MaxPixels               int     `json:"max_pixels"`
	MaxAspectRatio          float64 `json:"max_aspect_ratio"`
	ExperimentalAbovePixels int     `json:"experimental_above_pixels,omitempty"`
}

type DocOperation struct {
	ID     string     `json:"id"`
	Label  string     `json:"label"`
	Models []string   `json:"models,omitempty"`
	Fields []DocField `json:"fields"`
	Links  []DocLink  `json:"links,omitempty"`
}

type DocExample struct {
	ID             string             `json:"id"`
	Label          string             `json:"label"`
	Description    string             `json:"description,omitempty"`
	Models         []string           `json:"models,omitempty"`
	Request        DocRequest         `json:"request"`
	Bindings       []DocBinding       `json:"bindings,omitempty"`
	Response       map[string]any     `json:"response"`
	ResponseNote   string             `json:"response_note"`
	ResponseImages *DocResponseImages `json:"response_images,omitempty"`
}

type DocRequest struct {
	// Method defaults to POST for generation examples. Body kind "none" is
	// required for bodyless requests, including job polling with GET.
	Method   string            `json:"method,omitempty"`
	Endpoint string            `json:"endpoint"`
	Headers  map[string]string `json:"headers"`
	Body     DocBody           `json:"body"`
}

// DocBody uses the existing example renderer's wire contract, including
// camelCase inlineImages and mimeType. Only the selected kind's data is used.
type DocBody struct {
	Kind         string           `json:"kind"`
	Payload      map[string]any   `json:"payload,omitempty"`
	Fields       map[string]any   `json:"fields,omitempty"`
	Files        []DocFile        `json:"files,omitempty"`
	InlineImages []DocInlineImage `json:"inlineImages,omitempty"`
}

type DocFile struct {
	Field    string `json:"field"`
	File     string `json:"file"`
	MimeType string `json:"mimeType"`
}

type DocInlineImage struct {
	File string `json:"file"`
	// Path components are strings or nonnegative integer array indexes.
	Path []any `json:"path"`
}

type DocBinding struct {
	Source     string   `json:"source"`
	Optional   bool     `json:"optional,omitempty"`
	Transform  string   `json:"transform,omitempty"`
	Target     string   `json:"target"`
	Path       []string `json:"path"`
	OmitValues []string `json:"omit_values,omitempty"`
}

type DocResponseImages struct {
	Path      []string `json:"path"`
	DataField string   `json:"data_field"`
	MimeField string   `json:"mime_field,omitempty"`
	MimeType  string   `json:"mime_type,omitempty"`
	SkipField string   `json:"skip_field,omitempty"`
}

// MarshalJSON keeps required collections as arrays/objects on the wire even
// when a Go author uses their nil zero values for an empty collection.
func (d Documentation) MarshalJSON() ([]byte, error) {
	type wireDocumentation Documentation
	d.Overview = docArray(d.Overview)
	d.Models = append([]DocModel{}, d.Models...)
	for index := range d.Models {
		d.Models[index].Controls = docArray(d.Models[index].Controls)
	}
	d.Operations = append([]DocOperation{}, d.Operations...)
	for index := range d.Operations {
		d.Operations[index].Fields = docArray(d.Operations[index].Fields)
	}
	d.Examples = append([]DocExample{}, d.Examples...)
	for index := range d.Examples {
		if d.Examples[index].Request.Headers == nil {
			d.Examples[index].Request.Headers = map[string]string{}
		}
	}
	return json.Marshal(wireDocumentation(d))
}

func (body DocBody) MarshalJSON() ([]byte, error) {
	switch body.Kind {
	case "json":
		return json.Marshal(struct {
			Kind         string           `json:"kind"`
			Payload      map[string]any   `json:"payload"`
			InlineImages []DocInlineImage `json:"inlineImages,omitempty"`
		}{body.Kind, body.Payload, body.InlineImages})
	case "multipart":
		return json.Marshal(struct {
			Kind   string         `json:"kind"`
			Fields map[string]any `json:"fields"`
			Files  []DocFile      `json:"files"`
		}{body.Kind, body.Fields, docArray(body.Files)})
	default:
		type wireBody DocBody
		return json.Marshal(wireBody(body))
	}
}

func docArray[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

var docIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$`)
var docTemplate = regexp.MustCompile(`\{\{([A-Za-z0-9_.-]+)\}\}`)

func (d Documentation) Validate() error {
	if d.SchemaVersion != DocumentationSchemaVersionV1 {
		return fmt.Errorf("unsupported documentation schema version %q", d.SchemaVersion)
	}
	if err := validateDocValues(reflect.ValueOf(d), 0); err != nil {
		return err
	}
	encoded, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("documentation must contain JSON data: %w", err)
	}
	if len(encoded) > MaxDocumentationBytes {
		return fmt.Errorf("documentation exceeds %d bytes", MaxDocumentationBytes)
	}
	// Check all strings and JSON containers, including nested example values.
	var data any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&data); err != nil {
		return err
	}
	if err := validateDocJSON(data, 0); err != nil {
		return err
	}
	if err := validateDocTemplates(data, d.Models); err != nil {
		return err
	}
	for name, value := range map[string]string{"summary": d.Summary, "audience": d.Audience} {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("documentation %s is required", name)
		}
	}
	if d.GuideMarkdown != "" && strings.TrimSpace(d.GuideMarkdown) == "" {
		return fmt.Errorf("documentation guide_markdown cannot be blank")
	}
	if len(d.Operations) > 32 || len(d.Examples) > 32 {
		return fmt.Errorf("documentation supports at most 32 operations and examples")
	}
	if err := validateDocOverviewFields(d.Overview); err != nil {
		return err
	}
	if err := validateDocLinks(d.Links); err != nil {
		return err
	}
	modelIDs := map[string]bool{}
	for _, model := range d.Models {
		if err := validateDocID(model.ID, model.Label, modelIDs); err != nil {
			return fmt.Errorf("model: %w", err)
		}
		controls := map[string]bool{}
		for _, control := range model.Controls {
			if control.ID == "model" {
				return fmt.Errorf("model control ID is reserved")
			}
			if err := validateDocID(control.ID, control.Label, controls); err != nil {
				return fmt.Errorf("control: %w", err)
			}
			options := map[string]bool{}
			for _, option := range control.Options {
				if options[option.Value] || strings.TrimSpace(option.Label) == "" {
					return fmt.Errorf("control %q has duplicate or invalid options", control.ID)
				}
				options[option.Value] = true
			}
			if !options[control.Default] {
				return fmt.Errorf("control %q default must identify an option", control.ID)
			}
			if rules := control.SizeRules; rules != nil {
				if rules.Multiple < 1 || rules.MaxEdge < rules.Multiple || rules.MinPixels < 1 || rules.MaxPixels < rules.MinPixels || rules.MaxAspectRatio < 1 || math.IsNaN(rules.MaxAspectRatio) || math.IsInf(rules.MaxAspectRatio, 0) || rules.ExperimentalAbovePixels < 0 {
					return fmt.Errorf("control %q has invalid size rules", control.ID)
				}
			}
		}
		for _, control := range model.Controls {
			if control.DependsOn != "" && (!controls[control.DependsOn] || control.DependsOn == control.ID) {
				return fmt.Errorf("control %q has unknown or self dependency", control.ID)
			}
			if len(control.OptionLabels) > 0 && control.DependsOn == "" {
				return fmt.Errorf("control %q option labels require a dependency", control.ID)
			}
		}
	}
	operations := map[string]bool{}
	for _, operation := range d.Operations {
		if err := validateDocID(operation.ID, operation.Label, operations); err != nil {
			return fmt.Errorf("operation: %w", err)
		}
		if err := validateDocModelRefs(operation.Models, modelIDs); err != nil {
			return fmt.Errorf("operation %q: %w", operation.ID, err)
		}
		if err := validateDocFields(operation.Fields, modelIDs); err != nil {
			return err
		}
		if err := validateDocLinks(operation.Links); err != nil {
			return err
		}
	}
	if d.GenerateExample != "" {
		found := false
		for _, example := range d.Examples {
			if example.ID == d.GenerateExample {
				found = len(example.Models) == 0 && (example.Request.Method == "" || example.Request.Method == "POST") && (example.Request.Body.Kind == "json" || example.Request.Body.Kind == "multipart")
			}
		}
		if !found {
			return fmt.Errorf("generate_example must reference a submission example")
		}
	}
	examples := map[string]bool{}
	for _, example := range d.Examples {
		if err := validateDocID(example.ID, example.Label, examples); err != nil {
			return fmt.Errorf("example: %w", err)
		}
		if err := validateDocModelRefs(example.Models, modelIDs); err != nil {
			return fmt.Errorf("example %q: %w", example.ID, err)
		}
		if err := validateDocEndpoint(example.Request.Endpoint); err != nil {
			return fmt.Errorf("example %q: %w", example.ID, err)
		}
		switch example.Request.Method {
		case "", "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		default:
			return fmt.Errorf("unsupported example HTTP method %q", example.Request.Method)
		}
		if (example.Request.Method == "GET" || example.Request.Method == "HEAD") && example.Request.Body.Kind != "none" {
			return fmt.Errorf("GET and HEAD examples cannot contain a request body")
		}
		if example.Response == nil {
			return fmt.Errorf("example %q requires an object response", example.ID)
		}
		body := example.Request.Body
		for _, value := range []any{example.Response, body.Payload, body.Fields} {
			if err := validateDocExampleValue(reflect.ValueOf(value)); err != nil {
				return fmt.Errorf("example %q: %w", example.ID, err)
			}
		}
		var target map[string]any
		switch body.Kind {
		case "none":
			if body.Payload != nil || body.Fields != nil || len(body.Files) > 0 || len(body.InlineImages) > 0 {
				return fmt.Errorf("bodyless example cannot contain payload, fields or files")
			}
		case "json":
			if body.Payload == nil || body.Fields != nil || len(body.Files) > 0 {
				return fmt.Errorf("JSON example requires payload and cannot contain multipart fields or files")
			}
			target = body.Payload
		case "multipart":
			if body.Fields == nil || body.Payload != nil || len(body.InlineImages) > 0 {
				return fmt.Errorf("multipart example requires fields and cannot contain a JSON payload or inline images")
			}
			target = body.Fields
			for _, value := range body.Fields {
				if !isDocScalar(value) {
					return fmt.Errorf("multipart fields must contain strings or numbers")
				}
			}
		default:
			return fmt.Errorf("unsupported example body kind %q", body.Kind)
		}
		for header, value := range example.Request.Headers {
			if strings.TrimSpace(header) == "" || strings.ContainsAny(header+value, "\r\n") {
				return fmt.Errorf("invalid example header")
			}
		}
		for _, file := range body.Files {
			if file.Field == "" || file.File == "" || !strings.HasPrefix(file.MimeType, "image/") {
				return fmt.Errorf("invalid example file")
			}
		}
		for _, inline := range body.InlineImages {
			path, err := docInlinePath(inline.Path)
			if err != nil || inline.File == "" {
				return fmt.Errorf("invalid inline image")
			}
			if err := validateDocPath(path, false); err != nil {
				return err
			}
			if !docPathExists(target, path) {
				return fmt.Errorf("inline image path does not exist")
			}
		}
		targetModels := d.Models
		if len(example.Models) > 0 {
			allowed := map[string]bool{}
			for _, id := range example.Models {
				allowed[id] = true
			}
			targetModels = make([]DocModel, 0, len(example.Models))
			for _, model := range d.Models {
				if allowed[model.ID] {
					targetModels = append(targetModels, model)
				}
			}
		}
		boundPaths := map[string]bool{}
		for _, binding := range example.Bindings {
			if err := validateDocPath(binding.Path, false); err != nil {
				return err
			}
			if len(targetModels) == 0 {
				return fmt.Errorf("binding %q requires a model", binding.Source)
			}
			var sourceValues []string
			customSize := false
			allDimensions := true
			if binding.Source == "model" {
				if binding.Optional {
					return fmt.Errorf("model binding cannot be optional")
				}
				for _, model := range targetModels {
					sourceValues = append(sourceValues, model.ID)
				}
			} else {
				matched := 0
				for _, model := range targetModels {
					found := false
					for _, control := range model.Controls {
						if control.ID == binding.Source {
							found = true
							matched++
							customSize = customSize || control.SizeRules != nil || control.Dimensions
							allDimensions = allDimensions && (control.SizeRules != nil || control.Dimensions)
							for _, option := range control.Options {
								sourceValues = append(sourceValues, option.Value)
							}
						}
					}
					if !found && !binding.Optional {
						return fmt.Errorf("binding references unknown control %q for model %q", binding.Source, model.ID)
					}
				}
				if matched == 0 {
					return fmt.Errorf("binding %q does not match any model control", binding.Source)
				}
			}
			var bindingTarget any
			switch binding.Target {
			case "body":
				bindingTarget = target
			case "response":
				bindingTarget = example.Response
			default:
				return fmt.Errorf("unsupported binding target %q", binding.Target)
			}
			value, exists := docPathValue(bindingTarget, binding.Path)
			if !exists {
				return fmt.Errorf("binding path does not exist")
			}
			if !isDocScalar(value) {
				return fmt.Errorf("binding target must be a string or number")
			}
			pathKey := binding.Target + "\x00" + strings.Join(binding.Path, "\x00")
			if boundPaths[pathKey] {
				return fmt.Errorf("duplicate binding path")
			}
			boundPaths[pathKey] = true
			switch binding.Transform {
			case "":
			case "width", "height", "size_star", "size_colon":
				if binding.Source == "model" || !allDimensions {
					return fmt.Errorf("geometry transform requires a dimensions control")
				}
				_, text := value.(string)
				if (binding.Transform == "width" || binding.Transform == "height") == text {
					return fmt.Errorf("geometry transform target has incorrect type")
				}
				for _, source := range sourceValues {
					omitted := source == "custom"
					for _, omit := range binding.OmitValues {
						omitted = omitted || source == omit
					}
					if omitted {
						continue
					}
					parts := strings.Split(source, "x")
					if len(parts) != 2 {
						return fmt.Errorf("invalid geometry binding option")
					}
					width, e1 := strconv.ParseUint(parts[0], 10, 53)
					height, e2 := strconv.ParseUint(parts[1], 10, 53)
					if e1 != nil || e2 != nil || width == 0 || height == 0 || width > ((1<<53)-1)/height {
						return fmt.Errorf("invalid geometry binding option")
					}
				}
			default:
				return fmt.Errorf("unsupported binding transform %q", binding.Transform)
			}
			if _, text := value.(string); !text {
				if binding.Transform == "width" || binding.Transform == "height" {
					continue
				}
				if customSize {
					return fmt.Errorf("custom size control cannot bind a numeric target")
				}
				for _, source := range sourceValues {
					omitted := false
					for _, omit := range binding.OmitValues {
						omitted = omitted || source == omit
					}
					if omitted {
						continue
					}
					number, err := strconv.ParseFloat(strings.TrimSpace(source), 64)
					if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
						return fmt.Errorf("numeric binding source %q must be a finite number", source)
					}
				}
			}
		}
		if images := example.ResponseImages; images != nil {
			if err := validateDocPath(images.Path, true); err != nil {
				return err
			}
			if !validDocDottedPath(images.DataField) || (images.MimeField != "" && !validDocDottedPath(images.MimeField)) || (images.SkipField != "" && !validDocDottedPath(images.SkipField)) || (images.MimeType != "" && !strings.HasPrefix(images.MimeType, "image/")) {
				return fmt.Errorf("invalid response image descriptor")
			}
		}
	}
	return nil
}

func validateDocJSON(value any, depth int) error {
	if depth > 32 {
		return fmt.Errorf("documentation nesting exceeds 32 levels")
	}
	switch value := value.(type) {
	case string:
		if len(value) > 16384 || !utf8.ValidString(value) || strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
			return fmt.Errorf("documentation string is invalid or too long")
		}
		// Values are rendered as text. Only simple fact/model placeholders have
		// template semantics; expressions and executable markup are unsupported.
		remaining := docTemplate.ReplaceAllString(value, "")
		if strings.Contains(remaining, "{{") || strings.Contains(remaining, "}}") {
			return fmt.Errorf("unsupported documentation template")
		}
	case map[string]any:
		if len(value) > 64 {
			return fmt.Errorf("documentation object exceeds 64 fields")
		}
		for key, child := range value {
			if !validDocPathPart(key) {
				return fmt.Errorf("invalid documentation field %q", key)
			}
			if err := validateDocJSON(child, depth+1); err != nil {
				return err
			}
		}
	case []any:
		if len(value) > 64 {
			return fmt.Errorf("documentation array exceeds 64 entries")
		}
		for _, child := range value {
			if err := validateDocJSON(child, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateDocTemplates(value any, models []DocModel) error {
	switch value := value.(type) {
	case string:
		for _, match := range docTemplate.FindAllStringSubmatch(value, -1) {
			if match[1] == "model" {
				continue
			}
			if len(models) == 0 {
				return fmt.Errorf("unknown documentation fact %q", match[1])
			}
			for _, model := range models {
				if _, exists := model.Facts[match[1]]; !exists {
					return fmt.Errorf("unknown documentation fact %q for model %q", match[1], model.ID)
				}
			}
		}
	case map[string]any:
		for _, child := range value {
			if err := validateDocTemplates(child, models); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := validateDocTemplates(child, models); err != nil {
				return err
			}
		}
	}
	return nil
}

// Validate before marshaling so encoding/json cannot silently repair invalid
// UTF-8 and oversized inputs are rejected before allocating their JSON form.
func validateDocValues(value reflect.Value, depth int) error {
	if depth > 32 {
		return fmt.Errorf("documentation nesting exceeds 32 levels")
	}
	if !value.IsValid() {
		return nil
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return nil
		}
		return validateDocValues(value.Elem(), depth+1)
	case reflect.String:
		return validateDocJSON(value.String(), depth)
	case reflect.Map:
		if value.Len() > 64 {
			return fmt.Errorf("documentation object exceeds 64 fields")
		}
		iterator := value.MapRange()
		for iterator.Next() {
			if iterator.Key().Kind() != reflect.String || !validDocPathPart(iterator.Key().String()) {
				return fmt.Errorf("invalid documentation object key")
			}
			if err := validateDocValues(iterator.Value(), depth+1); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		if value.Len() > 64 {
			return fmt.Errorf("documentation array exceeds 64 entries")
		}
		for index := 0; index < value.Len(); index++ {
			if err := validateDocValues(value.Index(index), depth+1); err != nil {
				return err
			}
		}
	case reflect.Struct:
		for index := 0; index < value.NumField(); index++ {
			if value.Field(index).CanInterface() {
				if err := validateDocValues(value.Field(index), depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateDocID(id, label string, seen map[string]bool) error {
	if !docIdentifier.MatchString(id) || strings.TrimSpace(label) == "" || len(label) > 256 || seen[id] {
		return fmt.Errorf("invalid or duplicate ID %q", id)
	}
	seen[id] = true
	return nil
}

func validateDocOverviewFields(fields []DocField) error {
	for _, field := range fields {
		if strings.TrimSpace(field.Name) == "" || len(field.Name) > 256 || len(field.Models) > 0 {
			return fmt.Errorf("documentation overview field name is required and cannot filter by model")
		}
	}
	return nil
}

func validateDocFields(fields []DocField, modelIDs map[string]bool) error {
	for _, field := range fields {
		if strings.TrimSpace(field.Name) == "" || len(field.Name) > 256 {
			return fmt.Errorf("documentation field name is required and bounded")
		}
		if err := validateDocModelRefs(field.Models, modelIDs); err != nil {
			return err
		}
	}
	return nil
}

func validateDocModelRefs(refs []string, modelIDs map[string]bool) error {
	if len(refs) == 0 {
		return nil
	}
	if len(refs) > 64 || len(modelIDs) == 0 {
		return fmt.Errorf("invalid model filter")
	}
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if !modelIDs[ref] || seen[ref] {
			return fmt.Errorf("unknown or duplicate model reference %q", ref)
		}
		seen[ref] = true
	}
	return nil
}

func validateDocLinks(links []DocLink) error {
	for _, link := range links {
		if strings.TrimSpace(link.Label) == "" || len(link.Label) > 256 || strings.Contains(link.URL, "{{") {
			return fmt.Errorf("invalid documentation link")
		}
		if err := validateDocEndpoint(link.URL); err != nil {
			return err
		}
	}
	return nil
}

func validateDocEndpoint(endpoint string) error {
	if len(endpoint) > 2048 || strings.IndexFunc(endpoint, unicode.IsSpace) >= 0 {
		return fmt.Errorf("documentation URL is invalid")
	}
	parsed, err := url.Parse(docTemplate.ReplaceAllString(endpoint, "model"))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || strings.Contains(endpoint, "\\") {
		return fmt.Errorf("documentation URL must use HTTPS without user information")
	}
	// Templates may alter the path, never the scheme or destination host.
	prefix := strings.SplitN(endpoint, "/", 4)
	if len(prefix) < 3 || strings.Contains(prefix[2], "{{") {
		return fmt.Errorf("documentation URL host cannot be templated")
	}
	return nil
}

func validDocPathPart(part string) bool {
	return part != "" && len(part) <= 256 && utf8.ValidString(part) && strings.IndexFunc(part, unicode.IsControl) < 0 && part != "__proto__" && part != "prototype" && part != "constructor"
}

func validDocDottedPath(path string) bool {
	for _, part := range strings.Split(path, ".") {
		if !validDocPathPart(part) {
			return false
		}
	}
	return true
}

func validateDocPath(path []string, wildcard bool) error {
	if len(path) == 0 || len(path) > 32 {
		return fmt.Errorf("documentation path must contain 1 to 32 components")
	}
	for _, part := range path {
		if !validDocPathPart(part) || (!wildcard && part == "*") {
			return fmt.Errorf("invalid documentation path")
		}
	}
	return nil
}

func docInlinePath(path []any) ([]string, error) {
	result := make([]string, len(path))
	for index, part := range path {
		switch part := part.(type) {
		case string:
			result[index] = part
		case int:
			if part < 0 {
				return nil, fmt.Errorf("negative array index")
			}
			result[index] = strconv.Itoa(part)
		case float64:
			if part < 0 || part != math.Trunc(part) || part > 1<<31 {
				return nil, fmt.Errorf("invalid array index")
			}
			result[index] = strconv.FormatFloat(part, 'f', 0, 64)
		default:
			return nil, fmt.Errorf("path components must be strings or integer indexes")
		}
	}
	return result, nil
}

func docPathExists(value any, path []string) bool {
	_, exists := docPathValue(value, path)
	return exists
}

func docPathValue(value any, path []string) (any, bool) {
	if len(path) == 0 {
		return value, true
	}
	switch value := value.(type) {
	case map[string]any:
		next, ok := value[path[0]]
		if ok {
			return docPathValue(next, path[1:])
		}
	case []any:
		index, err := strconv.Atoi(path[0])
		if err == nil && index >= 0 && index < len(value) {
			return docPathValue(value[index], path[1:])
		}
	}
	return nil, false
}

func isDocScalar(value any) bool {
	switch value.(type) {
	case string, json.Number, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return true
	default:
		return false
	}
}

// Example values are plain JSON data. Custom marshalers and pointers cannot
// hide mutable private state in a frozen documentation snapshot.
func validateDocExampleValue(value reflect.Value) error {
	if !value.IsValid() {
		return nil
	}
	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return nil
		}
		return validateDocExampleValue(value.Elem())
	case reflect.Map:
		if value.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("example object keys must be strings")
		}
		iterator := value.MapRange()
		for iterator.Next() {
			if err := validateDocExampleValue(iterator.Value()); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		for index := 0; index < value.Len(); index++ {
			if err := validateDocExampleValue(value.Index(index)); err != nil {
				return err
			}
		}
	case reflect.String, reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return nil
	default:
		return fmt.Errorf("example values must be plain JSON data")
	}
	return nil
}

// CloneManifest copies all mutable metadata. Callers cannot mutate a frozen
// catalog through a result.
func CloneManifest(manifest Manifest) Manifest {
	manifest.Capabilities = append([]string(nil), manifest.Capabilities...)
	if manifest.ProtocolFamily != nil {
		family := *manifest.ProtocolFamily
		manifest.ProtocolFamily = &family
	}
	if manifest.Documentation != nil {
		manifest.Documentation = cloneDocumentationValue(reflect.ValueOf(manifest.Documentation)).Interface().(*Documentation)
	}
	return manifest
}

func cloneDocumentationValue(value reflect.Value) reflect.Value {
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		if value.Kind() == reflect.Pointer {
			result := reflect.New(value.Type().Elem())
			result.Elem().Set(cloneDocumentationValue(value.Elem()))
			return result
		}
		result := reflect.New(value.Type()).Elem()
		result.Set(cloneDocumentationValue(value.Elem()))
		return result
	case reflect.Map:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		result := reflect.MakeMapWithSize(value.Type(), value.Len())
		iterator := value.MapRange()
		for iterator.Next() {
			result.SetMapIndex(iterator.Key(), cloneDocumentationValue(iterator.Value()))
		}
		return result
	case reflect.Slice:
		if value.IsNil() {
			return reflect.Zero(value.Type())
		}
		result := reflect.MakeSlice(value.Type(), value.Len(), value.Len())
		for i := 0; i < value.Len(); i++ {
			result.Index(i).Set(cloneDocumentationValue(value.Index(i)))
		}
		return result
	case reflect.Array:
		result := reflect.New(value.Type()).Elem()
		for i := 0; i < value.Len(); i++ {
			result.Index(i).Set(cloneDocumentationValue(value.Index(i)))
		}
		return result
	case reflect.Struct:
		result := reflect.New(value.Type()).Elem()
		result.Set(value)
		for i := 0; i < value.NumField(); i++ {
			if result.Field(i).CanSet() && value.Field(i).CanInterface() {
				result.Field(i).Set(cloneDocumentationValue(value.Field(i)))
			}
		}
		return result
	default:
		return value
	}
}
