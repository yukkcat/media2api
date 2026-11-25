package channelpolicy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
)

func validateBodyPatch(value any) error {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if protectedBodyField(key) {
				return fmt.Errorf("request body field %q is controlled by routing or task execution", key)
			}
			if err := validateBodyPatch(child); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range value {
			if err := validateBodyPatch(child); err != nil {
				return err
			}
		}
	}
	return nil
}

// ApplyBody processes the projected submit payload. Numbers retain their exact
// JSON representation; explicit nulls count as present and arrays replace.
func (r Request) ApplyBody(body map[string]any) (map[string]any, error) {
	if !r.BodyEnabled {
		return body, nil
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err = decoder.Decode(&result); err != nil {
		return nil, err
	}
	before := protectedValues(result, "", nil)
	for _, patch := range []struct {
		fields   map[string]json.RawMessage
		defaults bool
	}{{r.BodyDefaults, true}, {r.BodyOverrides, false}} {
		var values map[string]any
		raw, err := json.Marshal(patch.fields)
		if err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&values); err != nil {
			return nil, err
		}
		mergeBody(result, values, patch.defaults)
	}
	for _, path := range r.BodyRemove {
		parts := strings.Split(path[1:], "/")
		for i := range parts {
			parts[i] = strings.ReplaceAll(strings.ReplaceAll(parts[i], "~1", "/"), "~0", "~")
		}
		removeBody(result, parts)
	}
	if !reflect.DeepEqual(before, protectedValues(result, "", nil)) {
		return nil, fmt.Errorf("request body rules cannot remove or replace routing or task execution fields")
	}
	return result, nil
}

func mergeBody(target, patch map[string]any, defaults bool) {
	for key, value := range patch {
		current, exists := target[key]
		object, isObject := value.(map[string]any)
		if existing, ok := current.(map[string]any); isObject && ok {
			mergeBody(existing, object, defaults)
			continue
		}
		if !defaults || !exists {
			target[key] = value
		}
	}
}

func protectedValues(value any, path string, result map[string]string) map[string]string {
	if result == nil {
		result = make(map[string]string)
	}
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			childPath := path + "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
			if protectedBodyField(key) {
				raw, _ := json.Marshal(child)
				result[childPath] = string(raw)
			}
			protectedValues(child, childPath, result)
		}
	case []any:
		for i, child := range value {
			protectedValues(child, path+"/"+strconv.Itoa(i), result)
		}
	}
	return result
}

func removeBody(value any, parts []string) any {
	if len(parts) == 0 {
		return value
	}
	switch value := value.(type) {
	case map[string]any:
		if len(parts) == 1 {
			delete(value, parts[0])
		} else if child, ok := value[parts[0]]; ok {
			value[parts[0]] = removeBody(child, parts[1:])
		}
	case []any:
		i, err := strconv.Atoi(parts[0])
		if err != nil || i < 0 || i >= len(value) {
			return value
		}
		if len(parts) == 1 {
			return append(value[:i:i], value[i+1:]...)
		}
		value[i] = removeBody(value[i], parts[1:])
	}
	return value
}

// ApplyHeaders runs before authentication/signing, never on auxiliary uploads.
func (r Request) ApplyHeaders(header http.Header) {
	if !r.HeadersEnabled {
		return
	}
	for name, value := range r.Headers {
		header.Set(name, value)
	}
}
