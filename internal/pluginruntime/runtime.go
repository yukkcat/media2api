// Package pluginruntime reports the catalogs actually held by serving processes.
// It is observational: heartbeat failures never participate in request admission.
package pluginruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	MaxEntries            = 4096
	MaxCatalogBytes       = 2 << 20
	MaxStoredCatalogBytes = 2 * MaxCatalogBytes
	MaxSnapshotBytes      = 16 << 20
	MaxNodes              = 256
	StaleAfter            = 90 * time.Second
)

type Entry struct {
	Kind       string `json:"kind"`
	ID         string `json:"id,omitempty"`
	Version    string `json:"version,omitempty"`
	Revision   string `json:"revision,omitempty"`
	Checksum   string `json:"checksum,omitempty"`
	AcceptsNew *bool  `json:"accepts_new,omitempty"`
}

type Node struct {
	ID         string
	Host       string
	Roles      []string
	Build      string
	StartedAt  time.Time
	LastSeenAt time.Time
	StoppedAt  *time.Time
	Entries    []Entry
}

type Snapshot struct {
	ObservedAt time.Time
	Nodes      []Node
}

type Reader interface {
	ListNodes(context.Context, string) (Snapshot, error)
}
type Store interface {
	Heartbeat(context.Context, Node) error
	Stop(context.Context, string) error
}
type Catalog interface{ RuntimeEntries() ([]Entry, error) }

func EncodeEntries(entries []Entry) ([]byte, error) {
	if len(entries) > MaxEntries {
		return nil, fmt.Errorf("plugin runtime catalog exceeds %d entries", MaxEntries)
	}
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.Kind != "client" && e.Kind != "provider" {
			return nil, fmt.Errorf("invalid runtime plugin kind")
		}
		if e.Revision == "" {
			if e.ID == "" || e.Version == "" || len(e.ID) > 256 || len(e.Version) > 128 || e.Checksum != "" {
				return nil, fmt.Errorf("invalid code plugin identity")
			}
		} else {
			digest, err := hex.DecodeString(e.Checksum)
			if e.ID != "" || e.Version != "" || len(e.Revision) > 128 || err != nil || len(digest) != 32 || e.Checksum != strings.ToLower(e.Checksum) {
				return nil, fmt.Errorf("invalid template plugin identity")
			}
		}
		key := e.Kind + "\x00" + e.ID + "\x00" + e.Version + "\x00" + e.Revision
		if seen[key] {
			return nil, fmt.Errorf("duplicate runtime plugin identity")
		}
		seen[key] = true
	}
	if entries == nil {
		entries = []Entry{}
	}
	raw, err := json.Marshal(entries)
	if err == nil && len(raw) > MaxCatalogBytes {
		return nil, fmt.Errorf("plugin runtime catalog exceeds byte budget")
	}
	return raw, err
}

type Reporter struct {
	store    Store
	node     Node
	snapshot func() ([]Entry, error)
	logger   *slog.Logger
}

func NewReporter(store Store, roles []string, build string, snapshot func() ([]Entry, error), logger *slog.Logger) (*Reporter, error) {
	if store == nil || snapshot == nil || len(roles) == 0 || len(build) > 512 {
		return nil, fmt.Errorf("invalid plugin runtime reporter configuration")
	}
	for i, role := range roles {
		if (role != "api" && role != "worker") || slices.Contains(roles[:i], role) {
			return nil, fmt.Errorf("invalid plugin runtime role")
		}
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Reporter{store: store, node: Node{ID: hex.EncodeToString(id[:]), Host: host, Roles: slices.Clone(roles), Build: build}, snapshot: snapshot, logger: logger}, nil
}

func (r *Reporter) report(ctx context.Context) error {
	entries, err := r.snapshot()
	if err != nil {
		return err
	}
	if _, err = EncodeEntries(entries); err != nil {
		return err
	}
	node := r.node
	node.Entries = entries
	return r.store.Heartbeat(ctx, node)
}

func (r *Reporter) Run(ctx context.Context) error {
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := r.store.Stop(stopCtx, r.node.ID); err != nil {
			r.logger.Warn("stop plugin runtime heartbeat", "error", err)
		}
	}()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return nil
		}
		reportCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := r.report(reportCtx)
		cancel()
		if err != nil && ctx.Err() == nil {
			r.logger.Warn("report plugin runtime catalog", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
