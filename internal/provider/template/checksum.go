package template

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

// DefinitionJSON returns the deterministic JSON representation of a compiled
// definition. It is the representation used when publishing and verifying a
// Protocol Template checksum. Compile normalizes method, path, protocol, and
// status casing before this representation is produced.
func (template *Template) DefinitionJSON() ([]byte, error) {
	if template == nil {
		return nil, fmt.Errorf("template is nil")
	}
	payload, err := json.Marshal(template.Definition())
	if err != nil {
		return nil, fmt.Errorf("encode Protocol Template definition: %w", err)
	}
	return payload, nil
}

// Checksum returns the SHA-256 checksum of DefinitionJSON. The checksum is a
// configuration identity, not a security credential; callers must still keep
// the definition itself in the protected control-plane store.
func (template *Template) Checksum() ([sha256.Size]byte, error) {
	payload, err := template.DefinitionJSON()
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return sha256.Sum256(payload), nil
}
