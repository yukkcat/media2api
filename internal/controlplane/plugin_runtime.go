package controlplane

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/yukkcat/media2api/internal/pluginruntime"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

var ErrPluginNotFound = errors.New("protocol plugin was not found")

type PluginRuntimeRequest struct{ Kind, ID, Version string }

type PluginRuntimeNode struct {
	ID         string    `json:"id"`
	Host       string    `json:"host"`
	Build      string    `json:"build"`
	StartedAt  time.Time `json:"started_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	Liveness   string    `json:"liveness"`
	State      string    `json:"state"`
	Revision   string    `json:"revision,omitempty"`
	Checksum   string    `json:"checksum,omitempty"`
	AcceptsNew *bool     `json:"accepts_new,omitempty"`
}

type PluginRuntimeStatus struct {
	ObservedAt time.Time           `json:"observed_at"`
	Nodes      []PluginRuntimeNode `json:"nodes"`
}

type PluginRuntimeReader interface {
	PluginRuntime(context.Context, PluginRuntimeRequest) (PluginRuntimeStatus, error)
}

type PluginRuntimeService struct {
	catalog PluginCatalogReader
	nodes   pluginruntime.Reader
}

func NewPluginRuntimeService(catalog PluginCatalogReader, nodes pluginruntime.Reader) *PluginRuntimeService {
	return &PluginRuntimeService{catalog: catalog, nodes: nodes}
}

func (s *PluginRuntimeService) PluginRuntime(ctx context.Context, request PluginRuntimeRequest) (PluginRuntimeStatus, error) {
	if err := (publicplugin.PluginKey{Kind: publicplugin.PluginKind(request.Kind), ID: request.ID, Version: request.Version}).Validate(); err != nil {
		return PluginRuntimeStatus{}, fmt.Errorf("%w: invalid plugin identity", ErrInvalidArgument)
	}
	if s == nil || s.catalog == nil || s.nodes == nil {
		return PluginRuntimeStatus{}, ErrPluginCatalogUnavailable
	}
	expected, err := s.find(ctx, request)
	if err != nil {
		return PluginRuntimeStatus{}, err
	}
	role := "api"
	if request.Kind == "provider" {
		role = "worker"
	}
	snapshot, err := s.nodes.ListNodes(ctx, role)
	if err != nil {
		return PluginRuntimeStatus{}, fmt.Errorf("read plugin runtime nodes: %w", err)
	}
	result := PluginRuntimeStatus{ObservedAt: snapshot.ObservedAt, Nodes: make([]PluginRuntimeNode, 0, len(snapshot.Nodes))}
	for _, node := range snapshot.Nodes {
		status := PluginRuntimeNode{ID: node.ID, Host: node.Host, Build: node.Build, StartedAt: node.StartedAt, LastSeenAt: node.LastSeenAt, Liveness: "online", State: "missing"}
		if node.StoppedAt != nil {
			status.Liveness = "stopped"
		} else if snapshot.ObservedAt.Sub(node.LastSeenAt) > pluginruntime.StaleAfter {
			status.Liveness = "stale"
		}
		for _, entry := range node.Entries {
			if entry.Kind != request.Kind {
				continue
			}
			if expected.RuntimeRevision != "" {
				if entry.Revision != expected.RuntimeRevision {
					continue
				}
				status.Revision, status.Checksum, status.AcceptsNew = entry.Revision, entry.Checksum, entry.AcceptsNew
				status.State = "mismatch"
				active := expected.Manifest.Lifecycle == publicplugin.LifecyclePublished
				if entry.Checksum == expected.Checksum && (request.Kind != "client" || (entry.AcceptsNew != nil && *entry.AcceptsNew == active)) {
					status.State = "loaded"
				}
			} else {
				execution := expected.Manifest.Key
				if expected.ExecutionKey != nil {
					execution = *expected.ExecutionKey
				}
				if entry.ID == execution.ID && entry.Version == execution.Version {
					status.State = "loaded"
				}
			}
		}
		result.Nodes = append(result.Nodes, status)
	}
	return result, nil
}

func (s *PluginRuntimeService) find(ctx context.Context, request PluginRuntimeRequest) (PluginDescriptor, error) {
	seen := map[string]bool{}
	after, snapshotID, count := "", "", 0
	for pages := 0; pages < 128; pages++ {
		if err := ctx.Err(); err != nil {
			return PluginDescriptor{}, err
		}
		page, err := s.catalog.ListPlugins(ctx, PluginCatalogRequest{Kind: request.Kind, After: after, Limit: MaxPageLimit})
		if err != nil {
			return PluginDescriptor{}, err
		}
		if pages > 0 && page.SnapshotID != snapshotID {
			return PluginDescriptor{}, ErrPluginCatalogChanged
		}
		snapshotID = page.SnapshotID
		if page.NextAfter != "" && len(page.Data) == 0 {
			return PluginDescriptor{}, ErrPluginCatalogUnavailable
		}
		count += len(page.Data)
		if count > 2*pluginruntime.MaxEntries+MaxPluginCatalogDescriptors {
			return PluginDescriptor{}, ErrPluginCatalogUnavailable
		}
		for _, item := range page.Data {
			if item.Manifest.Key.Kind == publicplugin.PluginKind(request.Kind) && item.Manifest.Key.ID == request.ID && item.Manifest.Key.Version == request.Version {
				return item, nil
			}
		}
		if page.NextAfter == "" {
			return PluginDescriptor{}, ErrPluginNotFound
		}
		if seen[page.NextAfter] {
			return PluginDescriptor{}, ErrPluginCatalogUnavailable
		}
		seen[page.NextAfter] = true
		after = page.NextAfter
	}
	return PluginDescriptor{}, ErrPluginCatalogUnavailable
}
