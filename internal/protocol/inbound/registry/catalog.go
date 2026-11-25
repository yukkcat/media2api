// Package registry owns the process-local Client Protocol route catalog.
// Protocol handlers remain responsible for decoding and rendering; this
// module only validates their immutable route declarations and mounts them.
package registry

import (
	"fmt"
	"net/http"
	"strings"

	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// Route is one HTTP pattern owned by a Client Protocol plugin. Patterns use
// net/http ServeMux syntax and are matched by the host, never by plugin code.
type Route struct {
	Pattern string
	Handler http.Handler
}

// Plugin is the host-visible identity and route declaration for one trusted
// Client Protocol implementation. Revision is intentionally explicit so a
// future Job can freeze the exact caller contract instead of relying on a
// mutable "latest" route.
type Plugin struct {
	ID       string
	Revision string
	// Manifest freezes the public Client identity carried by this route. A
	// zero Manifest is accepted for host-only test adapters; production
	// registrations should provide it so route metadata and public SDK
	// identity cannot drift apart.
	Manifest publicplugin.Manifest
	Routes   []Route
}

// Catalog is immutable after construction and safe for concurrent reads. It
// stores a copied, validated route list rather than a mutable ServeMux so a
// failed registration cannot partially alter the running API.
type Catalog struct {
	plugins []Plugin
}

// New validates and copies a complete Client Protocol route catalog. Duplicate
// plugin identities and route patterns fail closed before any handler is
// mounted.
func New(plugins ...Plugin) (*Catalog, error) {
	if len(plugins) == 0 {
		return nil, fmt.Errorf("at least one Client Protocol plugin is required")
	}
	seenPlugins := make(map[string]struct{}, len(plugins))
	seenRoutes := make(map[string]struct{})
	copied := make([]Plugin, 0, len(plugins))
	for index, plugin := range plugins {
		plugin.ID = strings.TrimSpace(plugin.ID)
		plugin.Revision = strings.TrimSpace(plugin.Revision)
		if !validIdentity(plugin.ID) {
			return nil, fmt.Errorf("Client Protocol plugin %d has an invalid ID", index)
		}
		if !validIdentity(plugin.Revision) {
			return nil, fmt.Errorf("Client Protocol plugin %q has an invalid revision", plugin.ID)
		}
		if !isZeroManifest(plugin.Manifest) {
			if err := validateManifest(plugin.Manifest, plugin.ID, plugin.Revision); err != nil {
				return nil, fmt.Errorf("Client Protocol plugin %s@%s manifest: %w", plugin.ID, plugin.Revision, err)
			}
			plugin.Manifest = publicplugin.CloneManifest(plugin.Manifest)
		}
		pluginKey := plugin.ID + "@" + plugin.Revision
		if _, exists := seenPlugins[pluginKey]; exists {
			return nil, fmt.Errorf("duplicate Client Protocol plugin %s", pluginKey)
		}
		seenPlugins[pluginKey] = struct{}{}
		if len(plugin.Routes) == 0 {
			return nil, fmt.Errorf("Client Protocol plugin %s declares no routes", pluginKey)
		}
		plugin.Routes = append([]Route(nil), plugin.Routes...)
		for routeIndex, route := range plugin.Routes {
			route.Pattern = strings.TrimSpace(route.Pattern)
			if route.Pattern == "" || !strings.HasPrefix(route.Pattern, "/") {
				return nil, fmt.Errorf("Client Protocol plugin %s route %d has an invalid pattern", pluginKey, routeIndex)
			}
			if route.Handler == nil {
				return nil, fmt.Errorf("Client Protocol plugin %s route %q has a nil handler", pluginKey, route.Pattern)
			}
			if _, exists := seenRoutes[route.Pattern]; exists {
				return nil, fmt.Errorf("duplicate Client Protocol route pattern %q", route.Pattern)
			}
			seenRoutes[route.Pattern] = struct{}{}
			plugin.Routes[routeIndex] = route
		}
		copied = append(copied, plugin)
	}
	return &Catalog{plugins: copied}, nil
}

// Plugins returns an immutable metadata snapshot. Route handlers are not
// exposed through this accessor, so callers can inspect identities without
// gaining a way to mutate the mounted ServeMux or host-owned adapters.
func (catalog *Catalog) Plugins() []Plugin {
	if catalog == nil {
		return nil
	}
	result := make([]Plugin, len(catalog.plugins))
	for index, registered := range catalog.plugins {
		result[index] = registered
		result[index].Routes = append([]Route(nil), registered.Routes...)
		result[index].Manifest = publicplugin.CloneManifest(registered.Manifest)
	}
	return result
}

// Handler constructs a fresh ServeMux from the immutable declarations. The
// catalog can therefore be shared by tests or future replicas without sharing
// mutable request routing state.
func (catalog *Catalog) Handler() (http.Handler, error) {
	if catalog == nil || len(catalog.plugins) == 0 {
		return nil, fmt.Errorf("Client Protocol route catalog is empty")
	}
	mux := http.NewServeMux()
	for _, plugin := range catalog.plugins {
		for _, route := range plugin.Routes {
			// New() already rejects duplicate patterns; Handle can still panic if
			// a future ServeMux syntax change makes two patterns conflict, so
			// convert that host-level failure into a normal construction error.
			if err := handleSafely(mux, route.Pattern, route.Handler); err != nil {
				return nil, fmt.Errorf("mount Client Protocol plugin %s@%s route %q: %w", plugin.ID, plugin.Revision, route.Pattern, err)
			}
		}
	}
	return mux, nil
}

func handleSafely(mux *http.ServeMux, pattern string, handler http.Handler) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("route pattern conflict: %v", recovered)
		}
	}()
	mux.Handle(pattern, handler)
	return nil
}

func validIdentity(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, character := range value {
		if (character < 'a' || character > 'z') &&
			(character < 'A' || character > 'Z') &&
			(character < '0' || character > '9') &&
			character != '-' && character != '_' && character != '.' && character != '/' {
			return false
		}
	}
	return true
}

func isZeroManifest(manifest publicplugin.Manifest) bool {
	return manifest.Key == (publicplugin.PluginKey{}) &&
		manifest.APIVersion == "" &&
		manifest.SchemaVersion == "" &&
		manifest.Name == "" &&
		manifest.Description == "" &&
		len(manifest.Capabilities) == 0 &&
		manifest.Documentation == nil &&
		manifest.ProtocolFamily == nil &&
		manifest.Lifecycle == ""
}

func validateManifest(manifest publicplugin.Manifest, routeID, routeRevision string) error {
	if err := manifest.Validate(); err != nil {
		return err
	}
	if manifest.Key.Kind != publicplugin.PluginKindClient {
		return fmt.Errorf("manifest kind must be %q", publicplugin.PluginKindClient)
	}
	if manifest.Lifecycle != publicplugin.LifecyclePublished {
		return fmt.Errorf("manifest lifecycle must be %q for an active route", publicplugin.LifecyclePublished)
	}
	if manifest.Key.ID != routeID || manifest.Key.Version != routeRevision {
		return fmt.Errorf("manifest identity %q does not match route %s@%s", manifest.Key.String(), routeID, routeRevision)
	}
	return nil
}
