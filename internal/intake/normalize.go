package intake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

func normalizeRawMessages(source map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	if len(source) == 0 {
		return nil, nil
	}
	normalized := make(map[string]json.RawMessage, len(source))
	for key, value := range source {
		decoder := json.NewDecoder(bytes.NewReader(value))
		decoder.UseNumber()
		var document any
		if err := decoder.Decode(&document); err != nil {
			return nil, fmt.Errorf("decode provider option %q: %w", key, err)
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("provider option %q contains trailing JSON", key)
		}
		canonical, err := json.Marshal(document)
		if err != nil {
			return nil, fmt.Errorf("canonicalize provider option %q: %w", key, err)
		}
		normalized[key] = canonical
	}
	return normalized, nil
}
