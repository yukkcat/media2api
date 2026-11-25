package custom

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/templatemap"
)

const (
	maxValueDepth = 16
	maxValueNodes = 512
	maxArrayItems = 64
	maxObjectKeys = 256
)

type valueKind uint8

const (
	valueInvalid valueKind = iota
	valueLiteral
	valueObject
	valueArray
	valueRef
	valueForEach
	valueOptional
	valueMissingOptional
	valueConcat
	valueEnum
)

type valueNode struct {
	enum     *templatemap.Enum
	kind     valueKind
	literal  json.RawMessage
	ref      string
	forEach  *forEachNode
	optional *valueNode
	object   map[string]*valueNode
	array    []*valueNode
}

type forEachNode struct {
	path string
	item *valueNode
}

type compileState struct {
	nodes int
}

func compileValue(raw json.RawMessage) (*valueNode, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var generic any
	if err := decoder.Decode(&generic); err != nil {
		return nil, fmt.Errorf("value is not valid JSON: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("value contains trailing JSON")
	}
	return compileGenericValue(generic, 0, &compileState{})
}

func compileGenericValue(generic any, depth int, state *compileState) (*valueNode, error) {
	if depth > maxValueDepth {
		return nil, fmt.Errorf("value nesting exceeds %d", maxValueDepth)
	}
	state.nodes++
	if state.nodes > maxValueNodes {
		return nil, fmt.Errorf("value node count exceeds %d", maxValueNodes)
	}
	switch typed := generic.(type) {
	case map[string]any:
		if len(typed) > maxObjectKeys {
			return nil, fmt.Errorf("object contains more than %d fields", maxObjectKeys)
		}
		controlCount := 0
		for key := range typed {
			if strings.HasPrefix(key, "$") {
				controlCount++
			}
		}
		if controlCount == 0 {
			result := &valueNode{kind: valueObject, object: make(map[string]*valueNode, len(typed))}
			for key, child := range typed {
				if key == "" || len(key) > maxPathBytes || strings.ContainsAny(key, "\x00\r\n") {
					return nil, fmt.Errorf("object field name is invalid")
				}
				compiled, err := compileGenericValue(child, depth+1, state)
				if err != nil {
					return nil, fmt.Errorf("field %q: %w", key, err)
				}
				result.object[key] = compiled
			}
			return result, nil
		}
		if controlCount != len(typed) {
			return nil, fmt.Errorf("control object cannot mix $ controls with ordinary fields")
		}
		if declaration, ok := typed["$enum"]; ok {
			if len(typed) != 1 {
				return nil, fmt.Errorf("$enum cannot contain other controls")
			}
			rule, err := templatemap.CompileEnum(declaration, depth, &state.nodes)
			if err != nil {
				return nil, err
			}
			return &valueNode{kind: valueEnum, ref: rule.Ref(), enum: rule}, nil
		}
		if rawRef, ok := typed["$ref"]; ok {
			if len(typed) != 1 {
				return nil, fmt.Errorf("$ref cannot contain other controls")
			}
			ref, ok := rawRef.(string)
			if !ok || strings.TrimSpace(ref) == "" {
				return nil, fmt.Errorf("$ref must be a non-empty string")
			}
			return &valueNode{kind: valueRef, ref: strings.TrimSpace(ref)}, nil
		}
		if rawForEach, ok := typed["$for_each"]; ok {
			if len(typed) != 1 {
				return nil, fmt.Errorf("$for_each cannot contain other controls")
			}
			declaration, ok := rawForEach.(map[string]any)
			if !ok || len(declaration) != 2 {
				return nil, fmt.Errorf("$for_each requires exactly path and item")
			}
			path, pathOK := declaration["path"].(string)
			item, itemOK := declaration["item"]
			if !pathOK || strings.TrimSpace(path) == "" || !itemOK {
				return nil, fmt.Errorf("$for_each requires path and item")
			}
			compiled, err := compileGenericValue(item, depth+2, state)
			if err != nil {
				return nil, fmt.Errorf("$for_each item: %w", err)
			}
			return &valueNode{kind: valueForEach, forEach: &forEachNode{path: strings.TrimSpace(path), item: compiled}}, nil
		}
		if rawOptional, ok := typed["$omit_if_missing"]; ok {
			if len(typed) != 1 {
				return nil, fmt.Errorf("$omit_if_missing cannot contain other controls")
			}
			compiled, err := compileGenericValue(rawOptional, depth+1, state)
			if err != nil {
				return nil, fmt.Errorf("$omit_if_missing value: %w", err)
			}
			return &valueNode{kind: valueMissingOptional, optional: compiled}, nil
		}
		if rawConcat, ok := typed["$concat"]; ok {
			if len(typed) != 1 {
				return nil, fmt.Errorf("$concat cannot contain other controls")
			}
			array, ok := rawConcat.([]any)
			if !ok || len(array) == 0 {
				return nil, fmt.Errorf("$concat requires an array of array-producing mappings")
			}
			inner, err := compileGenericValue(array, depth+1, state)
			if err != nil {
				return nil, err
			}
			return &valueNode{kind: valueConcat, array: inner.array}, nil
		}
		if rawOptional, ok := typed["$omit_if_empty"]; ok {
			if len(typed) != 1 {
				return nil, fmt.Errorf("$omit_if_empty cannot contain other controls")
			}
			compiled, err := compileGenericValue(rawOptional, depth+1, state)
			if err != nil {
				return nil, fmt.Errorf("$omit_if_empty value: %w", err)
			}
			return &valueNode{kind: valueOptional, optional: compiled}, nil
		}
		return nil, fmt.Errorf("unknown template control key")
	case []any:
		if len(typed) > maxArrayItems {
			return nil, fmt.Errorf("array contains more than %d items", maxArrayItems)
		}
		result := &valueNode{kind: valueArray, array: make([]*valueNode, 0, len(typed))}
		for index, child := range typed {
			compiled, err := compileGenericValue(child, depth+1, state)
			if err != nil {
				return nil, fmt.Errorf("array item %d: %w", index, err)
			}
			result.array = append(result.array, compiled)
		}
		return result, nil
	default:
		encoded, err := json.Marshal(generic)
		if err != nil {
			return nil, fmt.Errorf("encode literal: %w", err)
		}
		return &valueNode{kind: valueLiteral, literal: encoded}, nil
	}
}

// validateNodeReferences enforces the closed response context. Artifact
// fields are meaningful only inside a $for_each item, where one output is
// unambiguously selected.
func validateNodeReferences(node *valueNode, inLoop bool) error {
	if node == nil {
		return errors.New("value node is nil")
	}
	switch node.kind {
	case valueLiteral:
		if len(node.literal) == 0 || !json.Valid(node.literal) {
			return errors.New("literal is invalid JSON")
		}
	case valueRef:
		if err := validateReference(node.ref, inLoop); err != nil {
			return err
		}
	case valueObject:
		for key, child := range node.object {
			if err := validateNodeReferences(child, inLoop); err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
		}
	case valueArray:
		for index, child := range node.array {
			if err := validateNodeReferences(child, inLoop); err != nil {
				return fmt.Errorf("array item %d: %w", index, err)
			}
		}
	case valueForEach:
		if node.forEach == nil || node.forEach.item == nil {
			return errors.New("$for_each declaration is incomplete")
		}
		if err := validateCollectionReference(node.forEach.path); err != nil {
			return err
		}
		if err := validateNodeReferences(node.forEach.item, true); err != nil {
			return fmt.Errorf("$for_each item: %w", err)
		}
	case valueOptional:
		if node.optional == nil {
			return errors.New("$omit_if_empty value is missing")
		}
		return validateNodeReferences(node.optional, inLoop)
	default:
		return errors.New("value node kind is invalid")
	}
	return nil
}

func validateCollectionReference(reference string) error {
	switch strings.TrimSpace(reference) {
	case "job.result.artifacts", "job.artifacts":
		return nil
	default:
		return fmt.Errorf("$for_each path %q is not allow-listed", reference)
	}
}

func validateReference(reference string, inLoop bool) error {
	reference = strings.TrimSpace(reference)
	if reference == "" || len(reference) > maxPathBytes || strings.ContainsAny(reference, " \t\r\n") {
		return errors.New("template reference is invalid")
	}
	if strings.HasPrefix(reference, "artifact.") {
		if !inLoop {
			return errors.New("artifact references are only valid inside $for_each")
		}
		switch strings.TrimPrefix(reference, "artifact.") {
		case "id", "kind", "media_type", "url", "base64", "width", "height", "size_bytes", "duration_seconds", "created_at", "expires_at", "url_expires_at", "checksum_sha256", "content_status", "retention_status":
			return nil
		default:
			return fmt.Errorf("artifact reference %q is not allow-listed", reference)
		}
	}
	if strings.HasPrefix(reference, "job.result.image_contract.") {
		return validatePath(strings.TrimPrefix(reference, "job.result.image_contract."))
	}
	switch reference {
	case "request_id", "template.revision",
		"job.id", "job.status", "job.model", "job.media_kind", "job.operation",
		"job.created_at", "job.updated_at", "job.started_at", "job.completed_at",
		"job.cancel_requested", "job.metadata", "job.result.revised_prompt",
		"job.result.artifacts", "job.artifacts",
		"job.result.image_contract",
		"error.code", "error.message", "error.type", "error.param", "error.retryable", "error.retry_after_seconds":
		return nil
	default:
		return fmt.Errorf("template reference %q is not allow-listed", reference)
	}
}

type projectionRequirements struct {
	url    bool
	base64 bool
}

func resolveProjection(requested Projection, responses map[Phase]*valueNode) (Projection, error) {
	requirements := projectionRequirements{}
	for _, node := range responses {
		collectProjectionRequirements(node, &requirements)
	}
	requested = Projection(strings.ToLower(strings.TrimSpace(string(requested))))
	if requested == "" || requested == ProjectionAuto {
		switch {
		case requirements.url && requirements.base64:
			return "", errors.New("response templates require both URL and Base64 Artifact projections")
		case requirements.base64:
			return ProjectionBase64, nil
		case requirements.url:
			return ProjectionURL, nil
		default:
			return ProjectionMetadata, nil
		}
	}
	if !requested.Valid() {
		return "", fmt.Errorf("projection %q is invalid", requested)
	}
	if requested == ProjectionMetadata && (requirements.url || requirements.base64) {
		return "", errors.New("metadata projection cannot satisfy URL or Base64 references")
	}
	if requested == ProjectionURL && requirements.base64 {
		return "", errors.New("URL projection cannot satisfy Base64 references")
	}
	if requested == ProjectionBase64 && requirements.url {
		return "", errors.New("Base64 projection cannot satisfy URL references")
	}
	return requested, nil
}

func collectProjectionRequirements(node *valueNode, requirements *projectionRequirements) {
	if node == nil {
		return
	}
	switch node.kind {
	case valueRef:
		switch node.ref {
		case "artifact.url":
			requirements.url = true
		case "artifact.base64":
			requirements.base64 = true
		}
	case valueObject:
		for _, child := range node.object {
			collectProjectionRequirements(child, requirements)
		}
	case valueArray:
		for _, child := range node.array {
			collectProjectionRequirements(child, requirements)
		}
	case valueForEach:
		if node.forEach != nil {
			collectProjectionRequirements(node.forEach.item, requirements)
		}
	case valueOptional:
		collectProjectionRequirements(node.optional, requirements)
	}
}

type renderContext struct {
	budget           *renderBudget
	inbound          map[string]any
	item             any
	inItem           bool
	job              jobcontrol.Job
	artifacts        []jobcontrol.Artifact
	requestID        string
	templateRevision string
	current          *jobcontrol.Artifact
}

func (node *valueNode) eval(contextValue *renderContext) (any, bool, error) {
	if node == nil || contextValue == nil {
		return nil, false, errors.New("template render context is invalid")
	}
	if err := contextValue.budget.step(); err != nil {
		return nil, false, err
	}
	value, include, err := node.evalValue(contextValue)
	if err != nil || !include {
		return value, include, err
	}
	if err := contextValue.budget.account(node.kind, value); err != nil {
		return nil, false, err
	}
	return value, true, nil
}

func (node *valueNode) evalValue(contextValue *renderContext) (any, bool, error) {
	switch node.kind {
	case valueLiteral:
		value, err := decodeJSONValue(node.literal)
		return value, true, err
	case valueRef:
		return contextValue.resolve(node.ref)
	case valueObject:
		result := make(map[string]any, len(node.object))
		for key, child := range node.object {
			value, include, err := child.eval(contextValue)
			if err != nil {
				return nil, false, fmt.Errorf("render field %q: %w", key, err)
			}
			if include {
				result[key] = value
			}
		}
		return result, true, nil
	case valueArray:
		result := make([]any, 0, len(node.array))
		for index, child := range node.array {
			value, include, err := child.eval(contextValue)
			if err != nil {
				return nil, false, fmt.Errorf("render array item %d: %w", index, err)
			}
			if include {
				result = append(result, value)
			}
		}
		return result, true, nil
	case valueConcat:
		result := []any{}
		for _, child := range node.array {
			value, include, err := child.eval(contextValue)
			if err != nil {
				return nil, false, err
			}
			values, ok := value.([]any)
			if !include || !ok {
				return nil, false, errors.New("$concat item must produce an array")
			}
			if len(result)+len(values) > maxArrayItems {
				return nil, false, errors.New("$concat exceeds array item limit")
			}
			result = append(result, values...)
		}
		return result, true, nil
	case valueEnum:
		resolved, exists, err := contextValue.resolve(node.ref)
		if err != nil {
			return nil, false, err
		}
		if !exists {
			return nil, false, fmt.Errorf("required enum reference %s is missing", node.ref)
		}
		mapped, err := node.enum.Apply(resolved)
		return mapped, true, err
	case valueMissingOptional:
		resolved, exists, err := contextValue.resolveInbound(node.optional.ref)
		if err != nil || !exists || node.optional.kind != valueEnum {
			return resolved, exists, err
		}
		mapped, err := node.optional.enum.Apply(resolved)
		return mapped, true, err
	case valueForEach:
		if node.forEach == nil {
			return nil, false, errors.New("$for_each declaration is missing")
		}
		items, found, err := contextValue.resolve(node.forEach.path)
		if err != nil {
			return nil, false, err
		}
		if !found {
			return nil, false, fmt.Errorf("$for_each source %q is unavailable", node.forEach.path)
		}
		itemsArray, ok := items.([]any)
		if !ok {
			return nil, false, errors.New("$for_each source is not an array")
		}
		if len(itemsArray) > maxArrayItems {
			return nil, false, fmt.Errorf("$for_each source exceeds %d items", maxArrayItems)
		}
		if contextValue.inbound != nil {
			result := make([]any, 0, len(itemsArray))
			for index, item := range itemsArray {
				contextValue.item, contextValue.inItem = item, true
				value, include, itemErr := node.forEach.item.eval(contextValue)
				contextValue.item, contextValue.inItem = nil, false
				if itemErr != nil {
					return nil, false, fmt.Errorf("render request item %d: %w", index, itemErr)
				}
				if !include {
					return nil, false, errors.New("request loop cannot omit items")
				}
				result = append(result, value)
			}
			return result, true, nil
		}
		if len(itemsArray) != len(contextValue.artifacts) {
			return nil, false, errors.New("$for_each source does not match projected artifacts")
		}
		result := make([]any, 0, len(contextValue.artifacts))
		for index := range contextValue.artifacts {
			previous := contextValue.current
			artifact := contextValue.artifacts[index]
			contextValue.current = &artifact
			value, include, itemErr := node.forEach.item.eval(contextValue)
			contextValue.current = previous
			if itemErr != nil {
				return nil, false, fmt.Errorf("render $for_each item %d: %w", index, itemErr)
			}
			if include {
				result = append(result, value)
			}
		}
		return result, true, nil
	case valueOptional:
		if node.optional == nil {
			return nil, false, errors.New("$omit_if_empty value is missing")
		}
		value, include, err := node.optional.eval(contextValue)
		if err != nil {
			return nil, false, err
		}
		if !include || emptyValue(value) {
			return nil, false, nil
		}
		return value, true, nil
	default:
		return nil, false, errors.New("template value node kind is invalid")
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
		return nil, errors.New("literal contains trailing JSON")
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
	if contextValue.inbound != nil {
		value, found, err := contextValue.resolveInbound(reference)
		if err == nil && !found {
			err = fmt.Errorf("required image mapping reference %q is missing", reference)
		}
		return value, found, err
	}
	if strings.HasPrefix(reference, "job.result.image_contract.") {
		if contextValue.job.Result == nil || contextValue.job.Result.ImageContract == nil {
			return nil, false, nil
		}
		raw, err := json.Marshal(contextValue.job.Result.ImageContract)
		if err != nil {
			return nil, false, err
		}
		root, err := decodeJSONValue(raw)
		if err != nil {
			return nil, false, err
		}
		return lookupPath(root, strings.TrimPrefix(reference, "job.result.image_contract."))
	}
	switch reference {
	case "job.result.image_contract":
		if contextValue.job.Result == nil || contextValue.job.Result.ImageContract == nil {
			return nil, false, nil
		}
		return contextValue.job.Result.ImageContract.Clone(), true, nil
	case "request_id":
		return contextValue.requestID, contextValue.requestID != "", nil
	case "template.revision":
		return contextValue.templateRevision, contextValue.templateRevision != "", nil
	case "job.id":
		return contextValue.job.Snapshot.ID, contextValue.job.Snapshot.ID != "", nil
	case "job.status":
		return string(contextValue.job.Snapshot.Status), contextValue.job.Snapshot.Status != "", nil
	case "job.model":
		return contextValue.job.Snapshot.CanonicalRequest.PublicModelID, true, nil
	case "job.media_kind":
		return string(contextValue.job.Snapshot.CanonicalRequest.Kind), true, nil
	case "job.operation":
		return string(contextValue.job.Snapshot.CanonicalRequest.Operation), true, nil
	case "job.created_at":
		return timeValue(contextValue.job.Snapshot.CreatedAt)
	case "job.updated_at":
		return timeValue(contextValue.job.Snapshot.UpdatedAt)
	case "job.started_at":
		return timeValue(contextValue.job.Snapshot.StartedAt)
	case "job.completed_at":
		return timeValue(contextValue.job.Snapshot.CompletedAt)
	case "job.cancel_requested":
		return contextValue.job.Snapshot.CancelRequested, true, nil
	case "job.metadata":
		metadata := make(map[string]any, len(contextValue.job.Snapshot.Metadata))
		for key, value := range contextValue.job.Snapshot.Metadata {
			metadata[key] = value
		}
		return metadata, true, nil
	case "job.result.revised_prompt":
		if contextValue.job.Result == nil {
			return nil, false, nil
		}
		return contextValue.job.Result.RevisedPrompt, true, nil
	case "job.result.artifacts", "job.artifacts":
		if contextValue.job.Result == nil {
			return nil, false, nil
		}
		return contextValue.safeArtifacts(), true, nil
	case "error.code", "error.message", "error.type", "error.param", "error.retryable", "error.retry_after_seconds":
		return contextValue.resolveError(strings.TrimPrefix(reference, "error."))
	default:
		if strings.HasPrefix(reference, "artifact.") {
			if contextValue.current == nil {
				return nil, false, errors.New("artifact reference is only valid inside $for_each")
			}
			return resolveArtifactField(*contextValue.current, strings.TrimPrefix(reference, "artifact."))
		}
		return nil, false, fmt.Errorf("template reference %q is not allow-listed", reference)
	}
}

func timeValue(value time.Time) (any, bool, error) {
	if value.IsZero() {
		return nil, false, nil
	}
	return value.UTC().Format(time.RFC3339Nano), true, nil
}

func (contextValue *renderContext) safeArtifacts() []any {
	result := make([]any, 0, len(contextValue.artifacts))
	for _, artifact := range contextValue.artifacts {
		result = append(result, safeArtifactMetadata(artifact))
	}
	return result
}

func safeArtifactMetadata(artifact jobcontrol.Artifact) map[string]any {
	result := map[string]any{
		"id":               artifact.ID,
		"kind":             strings.ToLower(artifact.Kind),
		"content_status":   artifact.ContentStatus,
		"retention_status": artifact.RetentionStatus,
		"media_type":       artifact.MediaType,
		"size_bytes":       artifact.SizeBytes,
		"width":            artifact.Width,
		"height":           artifact.Height,
	}
	if artifact.DurationMillis > 0 {
		result["duration_seconds"] = float64(artifact.DurationMillis) / 1000
	}
	if artifact.ChecksumSHA256 != ([32]byte{}) {
		result["checksum_sha256"] = hex.EncodeToString(artifact.ChecksumSHA256[:])
	}
	if value, ok, _ := timeValue(artifact.CreatedAt); ok {
		result["created_at"] = value
	}
	if value, ok, _ := timeValue(artifact.ExpiresAt); ok {
		result["expires_at"] = value
	}
	if value, ok, _ := timeValue(artifact.URLExpiresAt); ok {
		result["url_expires_at"] = value
	}
	if artifact.URL != "" {
		result["url"] = artifact.URL
	}
	if artifact.Bytes != nil {
		result["base64"] = base64.StdEncoding.EncodeToString(artifact.Bytes)
	}
	return result
}

func resolveArtifactField(artifact jobcontrol.Artifact, field string) (any, bool, error) {
	switch field {
	case "id":
		return artifact.ID, artifact.ID != "", nil
	case "kind":
		return strings.ToLower(artifact.Kind), true, nil
	case "content_status":
		return artifact.ContentStatus, true, nil
	case "retention_status":
		return artifact.RetentionStatus, true, nil
	case "media_type":
		return artifact.MediaType, artifact.MediaType != "", nil
	case "url":
		return artifact.URL, artifact.URL != "", nil
	case "base64":
		if artifact.Bytes == nil {
			return nil, false, nil
		}
		return base64.StdEncoding.EncodeToString(artifact.Bytes), true, nil
	case "width":
		return artifact.Width, true, nil
	case "height":
		return artifact.Height, true, nil
	case "size_bytes":
		return artifact.SizeBytes, true, nil
	case "duration_seconds":
		return float64(artifact.DurationMillis) / 1000, true, nil
	case "checksum_sha256":
		if artifact.ChecksumSHA256 == ([32]byte{}) {
			return nil, false, nil
		}
		return hex.EncodeToString(artifact.ChecksumSHA256[:]), true, nil
	case "created_at":
		return timeValue(artifact.CreatedAt)
	case "expires_at":
		return timeValue(artifact.ExpiresAt)
	case "url_expires_at":
		return timeValue(artifact.URLExpiresAt)
	default:
		return nil, false, fmt.Errorf("artifact field %q is not allow-listed", field)
	}
}

func (contextValue *renderContext) resolveError(field string) (any, bool, error) {
	if contextValue.job.Error == nil {
		return nil, false, nil
	}
	source := contextValue.job.Error
	switch field {
	case "code":
		return source.Code, source.Code != "", nil
	case "message":
		return source.Message, source.Message != "", nil
	case "type":
		return source.Type, source.Type != "", nil
	case "param":
		return source.Param, source.Param != "", nil
	case "retryable":
		return source.Retryable, true, nil
	case "retry_after_seconds":
		return source.RetryAfterSeconds, true, nil
	default:
		return nil, false, fmt.Errorf("error field %q is not allow-listed", field)
	}
}

func (contextValue *renderContext) resolveInbound(ref string) (any, bool, error) {
	if strings.HasPrefix(ref, "input.") {
		return lookupPath(contextValue.inbound, strings.TrimPrefix(ref, "input."))
	}
	if contextValue.inItem {
		if ref == "item" {
			return contextValue.item, true, nil
		}
		if strings.HasPrefix(ref, "item.") {
			return lookupPath(contextValue.item, strings.TrimPrefix(ref, "item."))
		}
	}
	return nil, false, fmt.Errorf("request reference requires input or a scoped item")
}
