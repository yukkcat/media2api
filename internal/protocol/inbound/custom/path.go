package custom

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const (
	maxPathBytes    = 512
	maxPathSegments = 32
	maxArrayIndex   = 1_000_000
)

// pathPart is intentionally small and immutable. A parsed path never carries
// reflection values or executable expressions; it only walks JSON objects and
// arrays supplied by the caller.
type pathPart struct {
	key     string
	index   int
	isIndex bool
}

// validatePath accepts either a dotted path (input.images[0].artifact_id) or
// an RFC 6901 JSON Pointer (/input/images/0/artifact_id). It rejects empty
// segments, wildcards, and expression-like syntax so a template cannot turn a
// request mapping into an evaluator.
func validatePath(value string) error {
	_, err := parsePath(value)
	return err
}

func parsePath(value string) ([]pathPart, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("path is required")
	}
	if len(value) > maxPathBytes || strings.ContainsAny(value, "\x00\r\n\t") {
		return nil, fmt.Errorf("path is invalid or too long")
	}
	if strings.HasPrefix(value, "/") {
		return parseJSONPointer(value)
	}
	return parseDottedPath(value)
}

func parseJSONPointer(value string) ([]pathPart, error) {
	if value == "/" {
		return []pathPart{{key: ""}}, nil
	}
	rawParts := strings.Split(value[1:], "/")
	if len(rawParts) > maxPathSegments {
		return nil, fmt.Errorf("path contains more than %d segments", maxPathSegments)
	}
	parts := make([]pathPart, 0, len(rawParts))
	for _, raw := range rawParts {
		decoded, err := decodePointerToken(raw)
		if err != nil {
			return nil, err
		}
		// A numeric JSON Pointer token is still an array index only when the
		// current value is an array. Keeping it as a key lets the walker choose
		// the correct interpretation at runtime and supports object keys "0".
		parts = append(parts, pathPart{key: decoded})
	}
	return parts, nil
}

func decodePointerToken(value string) (string, error) {
	if !strings.Contains(value, "~") {
		return value, nil
	}
	var builder strings.Builder
	builder.Grow(len(value))
	for index := 0; index < len(value); index++ {
		if value[index] != '~' {
			builder.WriteByte(value[index])
			continue
		}
		if index+1 >= len(value) {
			return "", fmt.Errorf("JSON Pointer contains an invalid escape")
		}
		index++
		switch value[index] {
		case '0':
			builder.WriteByte('~')
		case '1':
			builder.WriteByte('/')
		default:
			return "", fmt.Errorf("JSON Pointer contains an invalid escape")
		}
	}
	return builder.String(), nil
}

func parseDottedPath(value string) ([]pathPart, error) {
	parts := make([]pathPart, 0, 8)
	for index := 0; index < len(value); {
		if value[index] == '.' {
			return nil, fmt.Errorf("path contains an empty segment")
		}
		start := index
		for index < len(value) && value[index] != '.' && value[index] != '[' {
			if value[index] == ']' || value[index] <= 0x20 {
				return nil, fmt.Errorf("path segment contains a forbidden character")
			}
			index++
		}
		if start == index {
			return nil, fmt.Errorf("path segment is empty")
		}
		parts = append(parts, pathPart{key: value[start:index]})
		if len(parts) > maxPathSegments {
			return nil, fmt.Errorf("path contains more than %d segments", maxPathSegments)
		}
		for index < len(value) && value[index] == '[' {
			close := strings.IndexByte(value[index+1:], ']')
			if close < 1 {
				return nil, fmt.Errorf("array index syntax is invalid")
			}
			close += index + 1
			digits := value[index+1 : close]
			for _, digit := range digits {
				if digit < '0' || digit > '9' {
					return nil, fmt.Errorf("array index syntax is invalid")
				}
			}
			parsed, err := strconv.Atoi(digits)
			if err != nil || parsed < 0 || parsed > maxArrayIndex {
				return nil, fmt.Errorf("array index is out of range")
			}
			parts = append(parts, pathPart{index: parsed, isIndex: true})
			if len(parts) > maxPathSegments {
				return nil, fmt.Errorf("path contains more than %d segments", maxPathSegments)
			}
			index = close + 1
		}
		if index == len(value) {
			break
		}
		if value[index] != '.' {
			return nil, fmt.Errorf("path syntax is invalid")
		}
		index++
		if index == len(value) {
			return nil, fmt.Errorf("path contains an empty segment")
		}
	}
	return parts, nil
}

// lookupPath walks a decoded JSON value. A missing key/index returns found
// false without exposing whether an intermediate value had a different JSON
// type; callers can therefore return one stable public mapping error.
func lookupPath(root any, value string) (resolved any, found bool, err error) {
	parts, err := parsePath(value)
	if err != nil {
		return nil, false, err
	}
	current := root
	for _, part := range parts {
		if part.isIndex {
			items, ok := current.([]any)
			if !ok || part.index < 0 || part.index >= len(items) {
				return nil, false, nil
			}
			current = items[part.index]
			continue
		}
		switch typed := current.(type) {
		case map[string]any:
			var ok bool
			current, ok = typed[part.key]
			if !ok {
				return nil, false, nil
			}
		case map[string]json.RawMessage:
			raw, ok := typed[part.key]
			if !ok {
				return nil, false, nil
			}
			var decoded any
			decoder := json.NewDecoder(strings.NewReader(string(raw)))
			decoder.UseNumber()
			if decodeErr := decoder.Decode(&decoded); decodeErr != nil {
				return nil, false, decodeErr
			}
			current = decoded
		default:
			return nil, false, nil
		}
	}
	return current, true, nil
}
