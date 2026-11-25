package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/pluginruntime"
)

type PluginRuntimeRepository struct{ pool *pgxpool.Pool }

func NewPluginRuntimeRepository(pool *pgxpool.Pool) *PluginRuntimeRepository {
	return &PluginRuntimeRepository{pool: pool}
}

func (r *PluginRuntimeRepository) Heartbeat(ctx context.Context, node pluginruntime.Node) error {
	raw, err := pluginruntime.EncodeEntries(node.Entries)
	if err != nil {
		return err
	}
	_, err = r.pool.Exec(ctx, `WITH prune AS (DELETE FROM plugin_runtime_nodes WHERE last_seen_at < now()-interval '24 hours')
		INSERT INTO plugin_runtime_nodes(id,host,roles,build,catalog) VALUES($1,$2,$3,$4,$5)
		ON CONFLICT(id) DO UPDATE SET catalog=excluded.catalog,last_seen_at=now()
		WHERE plugin_runtime_nodes.stopped_at IS NULL`, node.ID, node.Host, node.Roles, node.Build, raw)
	return err
}

func (r *PluginRuntimeRepository) Stop(ctx context.Context, id string) error {
	_, err := r.pool.Exec(ctx, `UPDATE plugin_runtime_nodes SET stopped_at=now() WHERE id=$1 AND stopped_at IS NULL`, id)
	return err
}

func (r *PluginRuntimeRepository) ListNodes(ctx context.Context, role string) (pluginruntime.Snapshot, error) {
	result := pluginruntime.Snapshot{Nodes: []pluginruntime.Node{}}
	if role != "api" && role != "worker" {
		return result, fmt.Errorf("invalid plugin runtime role")
	}
	// Both the observation clock and liveness timestamps come from PostgreSQL.
	// Read them in one statement so API clock skew cannot make stale nodes online.
	rows, err := r.pool.Query(ctx, `SELECT now(),id,host,roles,build,started_at,last_seen_at,stopped_at,catalog
		FROM plugin_runtime_nodes WHERE $1=ANY(roles) AND last_seen_at>=now()-interval '24 hours'
		ORDER BY last_seen_at DESC,id LIMIT $2`, role, pluginruntime.MaxNodes+1)
	if err != nil {
		return result, err
	}
	defer rows.Close()
	totalBytes := 0
	for rows.Next() {
		var node pluginruntime.Node
		var raw []byte
		if err := rows.Scan(&result.ObservedAt, &node.ID, &node.Host, &node.Roles, &node.Build, &node.StartedAt, &node.LastSeenAt, &node.StoppedAt, &raw); err != nil {
			return result, err
		}
		if len(raw) > pluginruntime.MaxStoredCatalogBytes {
			return result, fmt.Errorf("stored plugin runtime catalog exceeds byte budget")
		}
		if err := json.Unmarshal(raw, &node.Entries); err != nil {
			return result, err
		}
		encoded, err := pluginruntime.EncodeEntries(node.Entries)
		if err != nil {
			return result, fmt.Errorf("invalid stored runtime catalog: %w", err)
		}
		totalBytes += len(encoded)
		if totalBytes > pluginruntime.MaxSnapshotBytes {
			return result, fmt.Errorf("plugin runtime snapshot exceeds byte budget")
		}
		result.Nodes = append(result.Nodes, node)
	}
	if err := rows.Err(); err != nil {
		return result, err
	}
	if len(result.Nodes) > pluginruntime.MaxNodes {
		return result, fmt.Errorf("plugin runtime node count exceeds %d", pluginruntime.MaxNodes)
	}
	if result.ObservedAt.IsZero() {
		err = r.pool.QueryRow(ctx, `SELECT now()`).Scan(&result.ObservedAt)
	}
	return result, err
}
