package app

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/pluginruntime"
)

// runtimeEntries observes serving catalogs, never the Operator metadata projection.
func (a *Application) runtimeEntries() ([]pluginruntime.Entry, error) {
	entries := []pluginruntime.Entry{}
	if a.config.Role.IncludesAPI() {
		for _, declaration := range publicBuiltinClientProtocolDeclarations() {
			key := declaration.manifest.Key
			entries = append(entries, pluginruntime.Entry{Kind: "client", ID: key.ID, Version: key.Version})
		}
		for _, registration := range a.trustedClientRoutes {
			key := registration.client.Manifest().Key
			entries = append(entries, pluginruntime.Entry{Kind: "client", ID: key.ID, Version: key.Version})
		}
		if a.clientCatalog != nil {
			catalog, ok := a.clientCatalog.(pluginruntime.Catalog)
			if !ok {
				return nil, fmt.Errorf("Client catalog cannot report its runtime snapshot")
			}
			custom, err := catalog.RuntimeEntries()
			if err != nil {
				return nil, err
			}
			entries = append(entries, custom...)
		}
	}
	if a.config.Role.IncludesWorker() {
		catalog, ok := a.providerCatalog.(pluginruntime.Catalog)
		if !ok {
			return nil, fmt.Errorf("Provider catalog cannot report its runtime snapshot")
		}
		providers, err := catalog.RuntimeEntries()
		if err != nil {
			return nil, err
		}
		entries = append(entries, providers...)
	}
	return entries, nil
}
