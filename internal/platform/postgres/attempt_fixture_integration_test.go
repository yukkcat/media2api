package postgres

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func cloneIntegrationAttempt(t *testing.T, pool *pgxpool.Pool, tenantID, sourceID string, overrides map[string]any) {
	t.Helper()
	rows, err := pool.Query(t.Context(), `SELECT attname FROM pg_attribute
WHERE attrelid = 'attempts'::regclass AND attnum > 0 AND NOT attisdropped
  AND attgenerated = '' AND attidentity = '' ORDER BY attnum`)
	if err != nil {
		t.Fatalf("read writable Attempt columns: %v", err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(names) == 0 {
		t.Fatalf("read writable Attempt columns: %v", err)
	}
	columns, projection := make([]string, len(names)), make([]string, len(names))
	for index, name := range names {
		columns[index] = pgx.Identifier{name}.Sanitize()
		projection[index] = pgx.Identifier{"cloned", name}.Sanitize()
	}
	patch, err := json.Marshal(overrides)
	if err != nil {
		t.Fatalf("encode Attempt fixture overrides: %v", err)
	}
	// Generated columns must be recalculated from the cloned snapshot by PostgreSQL.
	query := fmt.Sprintf(`INSERT INTO attempts (%s)
SELECT %s FROM attempts AS source
CROSS JOIN LATERAL jsonb_populate_record(NULL::attempts, to_jsonb(source) || $3::jsonb) AS cloned
WHERE source.tenant_id = $1 AND source.id = $2`, strings.Join(columns, ","), strings.Join(projection, ","))
	result, err := pool.Exec(t.Context(), query, tenantID, sourceID, patch)
	if err != nil {
		t.Fatalf("clone Attempt fixture: %v", err)
	}
	if result.RowsAffected() != 1 {
		t.Fatalf("cloned %d Attempt rows, want 1", result.RowsAffected())
	}
}
