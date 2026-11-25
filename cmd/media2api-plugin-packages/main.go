// Generate the official versioned JSON packages from the host registrations.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/yukkcat/media2api/internal/app"
	"github.com/yukkcat/media2api/internal/controlplane"
)

type packageIndex struct {
	SchemaVersion string                           `json:"schema_version"`
	Name          string                           `json:"name"`
	Plugins       []controlplane.PluginSourceEntry `json:"plugins"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func encode(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	return append(raw, '\n'), err
}

// A generator must never make an existing immutable release change silently.
func immutableReleaseBytes(path string, raw []byte) ([]byte, error) {
	current, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if bytes.Equal(current, raw) {
		return current, nil
	}
	// Published JSON can have different object key ordering. Preserve its
	// original bytes for the index hash; any changed value needs a new version.
	var existing, generated any
	oldJSON, newJSON := json.NewDecoder(bytes.NewReader(current)), json.NewDecoder(bytes.NewReader(raw))
	oldJSON.UseNumber()
	newJSON.UseNumber()
	if json.Valid(current) && json.Valid(raw) && oldJSON.Decode(&existing) == nil && newJSON.Decode(&generated) == nil && reflect.DeepEqual(existing, generated) {
		return current, nil
	}
	return nil, fmt.Errorf("immutable protocol package differs: %s; publish a new package version", path)
}

func run() error {
	output := flag.String("output", "plugins", "package output directory")
	ref := flag.String("ref", "main", "Git ref for new version files; use a release tag or commit for publication")
	check := flag.Bool("check", false, "check generated files without writing")
	flag.Parse()
	return generate(*output, *ref, *check)
}

func generate(output, ref string, check bool) error {
	if ref == "" || strings.ContainsAny(ref, "/?#%\\ \t\r\n") {
		return fmt.Errorf("ref must be one GitHub URL path segment")
	}
	inputs, err := app.BuiltinProtocolPackages(context.Background())
	if err != nil {
		return err
	}
	pending := map[string][]byte{}
	baseline := make([]string, 0, len(inputs))
	for _, input := range inputs {
		name := "releases/" + input.ID + "-" + input.Version + ".json"
		raw, err := encode(struct {
			SchemaVersion string `json:"schema_version"`
			controlplane.ProtocolPluginInput
		}{controlplane.PluginReleaseSchema, input})
		if err != nil {
			return err
		}
		if _, err := controlplane.ParseProtocolPluginRelease(raw); err != nil {
			return fmt.Errorf("generated package %s: %w", name, err)
		}
		path := filepath.Join(output, filepath.FromSlash(name))
		current, err := immutableReleaseBytes(path, raw)
		if err != nil {
			return err
		}
		if current == nil && check {
			return fmt.Errorf("missing generated protocol package: %s", path)
		}
		if current != nil {
			raw = current
		}
		pending[name] = raw
		baseline = append(baseline, name)
	}
	// Preserve every historical release and its pinned source URL. Only the
	// baseline manifest decides which packages this build initializes.
	paths, err := filepath.Glob(filepath.Join(output, "releases", "*.json"))
	if err != nil {
		return err
	}
	for _, path := range paths {
		name := "releases/" + filepath.Base(path)
		if _, ok := pending[name]; ok {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		pending[name] = raw
	}
	previous := packageIndex{}
	indexPath := filepath.Join(output, "index.json")
	if raw, err := os.ReadFile(indexPath); err == nil {
		if err := json.Unmarshal(raw, &previous); err != nil {
			return err
		}
		if previous.SchemaVersion != controlplane.PluginIndexSchema {
			return fmt.Errorf("invalid existing plugin index schema")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	oldEntries := map[string]controlplane.PluginSourceEntry{}
	for _, entry := range previous.Plugins {
		oldEntries[entry.ID+"@"+entry.Version] = entry
	}
	entries := make([]controlplane.PluginSourceEntry, 0, len(pending))
	for name, raw := range pending {
		input, err := controlplane.ParseProtocolPluginRelease(raw)
		if err != nil {
			return fmt.Errorf("release %s: %w", name, err)
		}
		if name != "releases/"+input.ID+"-"+input.Version+".json" {
			return fmt.Errorf("release filename differs from package identity: %s", name)
		}
		digest := sha256.Sum256(raw)
		sum := hex.EncodeToString(digest[:])
		url := "https://raw.githubusercontent.com/yukkcat/media2api/" + ref + "/plugins/" + name
		if previous, ok := oldEntries[input.ID+"@"+input.Version]; ok {
			if previous.SHA256 != sum {
				return fmt.Errorf("published protocol package SHA256 changed: %s", name)
			}
			url = previous.URL
		}
		entries = append(entries, controlplane.PluginSourceEntry{ID: input.ID, Name: input.Name, Version: input.Version, URL: url, SHA256: sum, Description: input.Description})
	}
	if len(entries) > controlplane.MaxPluginSourceEntries {
		return fmt.Errorf("official plugin index exceeds %d entries", controlplane.MaxPluginSourceEntries)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ID != entries[j].ID {
			return entries[i].ID < entries[j].ID
		}
		return entries[i].Version < entries[j].Version
	})
	sort.Strings(baseline)
	manifest, err := encode(baseline)
	if err != nil {
		return err
	}
	index, err := encode(packageIndex{controlplane.PluginIndexSchema, "Media2API 官方协议", entries})
	if err != nil {
		return err
	}
	pending["bundled.json"], pending["index.json"] = manifest, index
	for name, raw := range pending {
		path := filepath.Join(output, filepath.FromSlash(name))
		if check {
			current, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if !bytes.Equal(current, raw) {
				return fmt.Errorf("stale generated protocol package: %s", path)
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return err
			}
			if err := os.WriteFile(path, raw, 0644); err != nil {
				return err
			}
		}
	}
	return nil
}
