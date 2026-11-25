// Package protocolpackages embeds versioned packages shipped with Media2API.
// The baseline manifest is separate from the remote index's historical releases.
package protocolpackages

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
)

//go:embed bundled.json releases
var files embed.FS

// Releases returns only the packages declared for initialization by this build.
// Historical remote releases can reference executors absent from a newer build.
func Releases() (map[string][]byte, error) {
	raw, err := files.ReadFile("bundled.json")
	if err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("bundled protocol package manifest is empty")
	}
	result := make(map[string][]byte, len(names))
	for _, name := range names {
		if !fs.ValidPath(name) || !strings.HasPrefix(name, "releases/") || !strings.HasSuffix(name, ".json") {
			return nil, fmt.Errorf("invalid bundled package path %q", name)
		}
		if _, exists := result[name]; exists {
			return nil, fmt.Errorf("duplicate bundled package %q", name)
		}
		raw, err := files.ReadFile(name)
		if err != nil {
			return nil, err
		}
		result[name] = raw
	}
	return result, nil
}
