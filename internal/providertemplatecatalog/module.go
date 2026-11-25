// Package providertemplatecatalog owns the process-local Provider Template
// Catalog Snapshot and its bounded PostgreSQL refresh loop.
package providertemplatecatalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/yukkcat/media2api/internal/pluginruntime"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
)

// Loader builds one complete, validated Provider Template Catalog Snapshot.
// Implementations must include built-in Adapter revisions and every published
// and retired Provider Template revision; they must never expose a partial
// catalog.
type Loader interface {
	LoadCatalog(context.Context) (*providerbuiltin.Catalog, error)
}

type Config struct {
	RefreshInterval time.Duration
	RefreshTimeout  time.Duration
	// TrustedRevisions are process-local Provider revisions registered by the
	// host at startup. They are merged into every database template snapshot;
	// refresh must never make a trusted Provider disappear.
	TrustedRevisions []providerbuiltin.Revision
}

// Module serves lock-free routing and provider-resolution lookups from one
// immutable snapshot and serializes refreshes. A failed load leaves the last
// valid snapshot active.
type Module struct {
	loader          Loader
	refreshInterval time.Duration
	refreshTimeout  time.Duration
	logger          *slog.Logger
	refreshToken    chan struct{}
	trusted         []providerbuiltin.Revision
	current         atomic.Pointer[providerbuiltin.Catalog]
}

func New(config Config, initial *providerbuiltin.Catalog, loader Loader, logger *slog.Logger) (*Module, error) {
	if initial == nil {
		return nil, errors.New("initial Provider Template Catalog Snapshot is required")
	}
	if loader == nil {
		return nil, errors.New("Provider Template Catalog loader is required")
	}
	if config.RefreshInterval <= 0 || config.RefreshTimeout <= 0 || config.RefreshTimeout > config.RefreshInterval {
		return nil, errors.New("Provider Template Catalog refresh interval and timeout are invalid")
	}
	if logger == nil {
		logger = slog.Default()
	}
	trusted := append([]providerbuiltin.Revision(nil), config.TrustedRevisions...)
	merged, err := initial.WithTrustedRevisions(trusted...)
	if err != nil {
		return nil, fmt.Errorf("register trusted Provider revisions: %w", err)
	}
	module := &Module{
		loader:          loader,
		refreshInterval: config.RefreshInterval,
		refreshTimeout:  config.RefreshTimeout,
		logger:          logger,
		refreshToken:    make(chan struct{}, 1),
		trusted:         trusted,
	}
	module.current.Store(merged)
	return module, nil
}

// Resolve returns the exact revision frozen in an Attempt from one current
// immutable Catalog Snapshot.
func (module *Module) Resolve(snapshot provider.ExecutionSnapshot) (providerbuiltin.Revision, bool) {
	if module == nil {
		return providerbuiltin.Revision{}, false
	}
	catalog := module.current.Load()
	if catalog == nil {
		return providerbuiltin.Revision{}, false
	}
	return catalog.Resolve(snapshot)
}

// ResolveCapabilityPlanner returns the matching planner from the same current
// Catalog Snapshot used by Provider Resolution.
func (module *Module) ResolveCapabilityPlanner(snapshot provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
	if module == nil {
		return nil, false
	}
	catalog := module.current.Load()
	if catalog == nil {
		return nil, false
	}
	return catalog.ResolveCapabilityPlanner(snapshot)
}

// CodePluginDescriptors reads one immutable runtime snapshot. A refresh cannot
// mix entries from different catalogs, and a failed refresh leaves this view on
// the same last-valid snapshot used by routing and Provider resolution.
func (module *Module) CodePluginDescriptors() []providerbuiltin.CodePluginDescriptor {
	if module == nil {
		return nil
	}
	catalog := module.current.Load()
	if catalog == nil {
		return nil
	}
	return catalog.CodePluginDescriptors()
}

// RuntimeEntries reads the same snapshot used by Resolve.
func (module *Module) RuntimeEntries() ([]pluginruntime.Entry, error) {
	if module == nil {
		return nil, errors.New("Provider Template Catalog Module is nil")
	}
	catalog := module.current.Load()
	if catalog == nil {
		return nil, errors.New("Provider Template Catalog Snapshot is missing")
	}
	return catalog.RuntimeEntries()
}

// Refresh loads and validates a complete replacement before publishing it in
// one atomic operation. Calls are serialized so an older, slower load cannot
// overwrite a newer snapshot.
func (module *Module) Refresh(ctx context.Context) error {
	if module == nil || module.loader == nil || module.refreshToken == nil {
		return errors.New("Provider Template Catalog Module is not configured")
	}
	if ctx == nil {
		return errors.New("context is required")
	}
	select {
	case module.refreshToken <- struct{}{}:
		defer func() { <-module.refreshToken }()
	case <-ctx.Done():
		return ctx.Err()
	}

	refreshContext, cancel := context.WithTimeout(ctx, module.refreshTimeout)
	defer cancel()
	if err := refreshContext.Err(); err != nil {
		return err
	}
	next, err := module.loader.LoadCatalog(refreshContext)
	if err != nil {
		return fmt.Errorf("load Provider Template Catalog Snapshot: %w", err)
	}
	if next == nil {
		return errors.New("loaded Provider Template Catalog Snapshot is nil")
	}
	if err := refreshContext.Err(); err != nil {
		return err
	}
	merged, err := next.WithTrustedRevisions(module.trusted...)
	if err != nil {
		return fmt.Errorf("register trusted Provider revisions in refreshed snapshot: %w", err)
	}
	if err := refreshContext.Err(); err != nil {
		return err
	}
	module.current.Store(merged)
	return nil
}

// Run refreshes after each interval until shutdown. Refresh failures are
// reported but do not make routing or existing Attempts unavailable or discard
// the last snapshot.
func (module *Module) Run(ctx context.Context) error {
	if module == nil || module.loader == nil || module.current.Load() == nil {
		return errors.New("Provider Template Catalog Module is not configured")
	}
	if ctx == nil {
		return errors.New("context is required")
	}
	ticker := time.NewTicker(module.refreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := module.Refresh(ctx); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				module.logger.Warn("Provider Template Catalog refresh failed; retaining previous snapshot", "error", err)
				continue
			}
			module.logger.Debug("Provider Template Catalog Snapshot refreshed")
		}
	}
}

var _ providerbuiltin.RevisionCatalog = (*Module)(nil)
