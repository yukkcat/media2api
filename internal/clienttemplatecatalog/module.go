// Package clienttemplatecatalog owns the process-local Client Template
// Catalog Snapshot and its bounded PostgreSQL refresh loop.
package clienttemplatecatalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/yukkcat/media2api/internal/pluginruntime"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

// Loader builds one complete, validated Client Template Catalog Snapshot.
// Implementations must not expose a partially loaded catalog.
type Loader interface {
	LoadCatalog(context.Context) (*customin.MemoryCatalog, error)
}

type Config struct {
	RefreshInterval time.Duration
	RefreshTimeout  time.Duration
}

// Module serves lock-free request-path lookups from one immutable snapshot and
// serializes refreshes. A failed load leaves the last valid snapshot active.
type Module struct {
	loader          Loader
	refreshInterval time.Duration
	refreshTimeout  time.Duration
	logger          *slog.Logger
	refreshToken    chan struct{}
	current         atomic.Pointer[customin.MemoryCatalog]
}

func New(config Config, initial *customin.MemoryCatalog, loader Loader, logger *slog.Logger) (*Module, error) {
	if initial == nil {
		return nil, errors.New("initial Client Template Catalog Snapshot is required")
	}
	if loader == nil {
		return nil, errors.New("Client Template Catalog loader is required")
	}
	if config.RefreshInterval <= 0 || config.RefreshTimeout <= 0 || config.RefreshTimeout > config.RefreshInterval {
		return nil, errors.New("Client Template Catalog refresh interval and timeout are invalid")
	}
	if logger == nil {
		logger = slog.Default()
	}
	module := &Module{
		loader:          loader,
		refreshInterval: config.RefreshInterval,
		refreshTimeout:  config.RefreshTimeout,
		logger:          logger,
		refreshToken:    make(chan struct{}, 1),
	}
	module.current.Store(initial)
	return module, nil
}

func (module *Module) RuntimeEntries() ([]pluginruntime.Entry, error) {
	if module == nil {
		return nil, errors.New("Client Template Catalog Module is nil")
	}
	catalog := module.current.Load()
	if catalog == nil {
		return nil, errors.New("Client Template Catalog Snapshot is missing")
	}
	return catalog.RuntimeEntries()
}

func (module *Module) Resolve(revision string) (*customin.Template, bool) {
	if module == nil {
		return nil, false
	}
	catalog := module.current.Load()
	if catalog == nil {
		return nil, false
	}
	return catalog.Resolve(revision)
}

func (module *Module) ResolveForCreate(revision string) (*customin.Template, bool) {
	template, createAllowed, found := module.ResolveForIntake(revision)
	return template, found && createAllowed
}

// ResolveForIntake delegates one complete lifecycle decision to the same
// immutable Catalog Snapshot. It prevents a request from observing a retired
// revision in one lookup and a different snapshot in a second create lookup.
func (module *Module) ResolveForIntake(revision string) (*customin.Template, bool, bool) {
	if module == nil {
		return nil, false, false
	}
	catalog := module.current.Load()
	if catalog == nil {
		return nil, false, false
	}
	return catalog.ResolveForIntake(revision)
}

// Refresh loads and validates a complete replacement before publishing it in
// one atomic operation. Calls are serialized so an older, slower load cannot
// overwrite a newer snapshot.
func (module *Module) Refresh(ctx context.Context) error {
	if module == nil || module.loader == nil || module.refreshToken == nil {
		return errors.New("Client Template Catalog Module is not configured")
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
	next, err := module.loader.LoadCatalog(refreshContext)
	if err != nil {
		return fmt.Errorf("load Client Template Catalog Snapshot: %w", err)
	}
	if next == nil {
		return errors.New("loaded Client Template Catalog Snapshot is nil")
	}
	module.current.Store(next)
	return nil
}

// Run refreshes after each interval until shutdown. Refresh failures are
// reported but do not make the API unavailable or discard the last snapshot.
func (module *Module) Run(ctx context.Context) error {
	if module == nil || module.loader == nil || module.current.Load() == nil {
		return errors.New("Client Template Catalog Module is not configured")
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
				module.logger.Warn("Client Template Catalog refresh failed; retaining previous snapshot", "error", err)
				continue
			}
			module.logger.Debug("Client Template Catalog Snapshot refreshed")
		}
	}
}

var _ customin.Catalog = (*Module)(nil)
