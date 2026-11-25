package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	bundledplugins "github.com/yukkcat/media2api/plugins"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// BuiltinProtocolPackages exports package metadata from the actual registered
// executors. It keeps release documents and runtime declarations from drifting.
func BuiltinProtocolPackages(ctx context.Context) ([]controlplane.ProtocolPluginInput, error) {
	application := New(Config{}, nil, "protocol-package-export")
	catalog, err := application.buildPluginCatalog()
	if err != nil {
		return nil, err
	}
	page, err := catalog.ListPlugins(ctx, controlplane.PluginCatalogRequest{Limit: 100})
	if err != nil {
		return nil, err
	}
	type pair struct {
		client, provider *controlplane.PluginDescriptor
	}
	families := map[string]*pair{}
	for _, descriptor := range page.Data {
		family := descriptor.Manifest.ProtocolFamily
		if family == nil || !strings.HasPrefix(family.ID, "media2api/") {
			continue
		}
		identity := family.ID + "@" + descriptor.Manifest.Key.Version
		entry := families[identity]
		if entry == nil {
			entry = &pair{}
			families[identity] = entry
		}
		if descriptor.Manifest.Key.Kind == publicplugin.PluginKindClient {
			if entry.client != nil {
				return nil, fmt.Errorf("duplicate client for bundled family %s", identity)
			}
			entry.client = &descriptor
		} else {
			if entry.provider != nil {
				return nil, fmt.Errorf("duplicate provider for bundled family %s", identity)
			}
			entry.provider = &descriptor
		}
	}
	result := make([]controlplane.ProtocolPluginInput, 0, len(families))
	for identity, entry := range families {
		if entry.client == nil || entry.provider == nil {
			return nil, fmt.Errorf("bundled family %s requires both directions", identity)
		}
		family := entry.client.Manifest.ProtocolFamily
		definition := func(descriptor *controlplane.PluginDescriptor) json.RawMessage {
			value, _ := json.Marshal(map[string]any{"executor": controlplane.ExecutorReference{ID: descriptor.Manifest.Key.ID, Version: descriptor.Manifest.Key.Version}})
			return value
		}
		input := controlplane.ProtocolPluginInput{
			ID: strings.TrimPrefix(family.ID, "media2api/"), Name: family.Name, Author: family.Author,
			Version: entry.client.Manifest.Key.Version, Description: entry.client.Manifest.Description,
			ClientDocumentation: entry.client.Manifest.Documentation, ProviderDocumentation: entry.provider.Manifest.Documentation,
			ClientDefinition: definition(entry.client), ProviderDefinition: definition(entry.provider),
		}
		validated, err := controlplane.ValidateProtocolPlugin(input)
		if err != nil {
			return nil, fmt.Errorf("bundled family %s: %w", identity, err)
		}
		if err := controlplane.ValidateProtocolPluginExecutors(validated.Input, catalog); err != nil {
			return nil, err
		}
		result = append(result, validated.Input)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result, nil
}

func (a *Application) ensureBundledProtocolPackages(ctx context.Context, pool *pgxpool.Pool) error {
	catalog, err := a.buildPluginCatalog()
	if err != nil {
		return err
	}
	files, err := bundledplugins.Releases()
	if err != nil {
		return err
	}
	inputs := make([]controlplane.ProtocolPluginInput, 0, len(files))
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		input, err := controlplane.ParseProtocolPluginRelease(files[name])
		if err != nil {
			return fmt.Errorf("read bundled protocol package %s: %w", name, err)
		}
		if err := controlplane.ValidateProtocolPluginExecutors(input, catalog); err != nil {
			return fmt.Errorf("resolve bundled protocol package %s: %w", name, err)
		}
		inputs = append(inputs, input)
	}
	repository, err := postgresplatform.NewProtocolPluginRepository(pool)
	if err != nil {
		return err
	}
	return repository.EnsureBundledProtocolPlugins(ctx, inputs)
}
