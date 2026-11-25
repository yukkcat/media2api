package media

import (
	"encoding/json"
	"fmt"
	"strings"
)

func validSourceFormat(value string) bool {
	return value == "" || value == "URL" || value == "BASE64"
}

// ProtocolExtras contains only unmapped top-level parameters. Official options
// remain in the image contract, independent of the passthrough toggle.
type ProtocolExtras struct {
	Protocol string                     `json:"protocol"`
	Fields   map[string]json.RawMessage `json:"fields"`
}

// SplitProtocolParameters separates official wire fields from optional extras.
// It does not modify the input, and validates extras before input artifacts are
// written or the request crosses the durable job boundary.
func SplitProtocolParameters(protocol string, fields map[string]json.RawMessage, official func(string) bool) (map[string]json.RawMessage, *ProtocolExtras, error) {
	known := make(map[string]json.RawMessage, len(fields))
	extras := &ProtocolExtras{Protocol: protocol, Fields: make(map[string]json.RawMessage)}
	for name, value := range fields {
		copy := append(json.RawMessage(nil), value...)
		if official(name) {
			known[name] = copy
		} else {
			extras.Fields[name] = copy
		}
	}
	if len(extras.Fields) == 0 {
		return known, nil, nil
	}
	if err := extras.Validate(); err != nil {
		return nil, nil, err
	}
	return known, extras, nil
}

func (e *ProtocolExtras) Validate() error {
	if e == nil {
		return nil
	}
	if strings.TrimSpace(e.Protocol) == "" || len(e.Fields) > 32 {
		return fmt.Errorf("extra parameters require a protocol and at most 32 fields")
	}
	for name, value := range e.Fields {
		if name == "" || len(name) > 128 || !json.Valid(value) {
			return fmt.Errorf("invalid extra parameter %q", name)
		}
	}
	raw, err := json.Marshal(e)
	if err != nil || len(raw) > 64<<10 {
		return fmt.Errorf("extra parameters must not exceed 64 KiB")
	}
	return nil
}

func (e *ProtocolExtras) Clone() *ProtocolExtras {
	if e == nil {
		return nil
	}
	clone := &ProtocolExtras{Protocol: e.Protocol, Fields: make(map[string]json.RawMessage, len(e.Fields))}
	for name, value := range e.Fields {
		clone.Fields[name] = append(json.RawMessage(nil), value...)
	}
	return clone
}

// RestoreInputMetadata retains transport intent when a codec rebuilds bindings
// from IR assets. Only admitted artifact IDs are matched.
func (r *Request) RestoreInputMetadata(source Request) {
	lookup := make(map[string]ArtifactReference, len(source.Inputs)+1)
	for _, ref := range source.Inputs {
		lookup[ref.ArtifactID] = ref
	}
	if source.Mask != nil {
		lookup[source.Mask.ArtifactID] = *source.Mask
	}
	restore := func(ref *ArtifactReference) {
		if original, ok := lookup[ref.ArtifactID]; ok {
			ref.SourceFormat = original.SourceFormat
			if original.MediaType != "" {
				ref.MediaType = original.MediaType
			}
		}
	}
	for i := range r.Inputs {
		restore(&r.Inputs[i])
	}
	if r.Mask != nil {
		restore(r.Mask)
	}
}
