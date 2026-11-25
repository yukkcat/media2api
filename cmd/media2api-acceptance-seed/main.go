// Command media2api-acceptance-seed configures the disposable local Compose
// database to use the acceptance fake HTTP upstream. It is test tooling only;
// it must not be used to provision production credentials.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

const defaultMasterKey = "0123456789abcdef0123456789abcdef"

func main() {
	databaseURL := os.Getenv("DATABASE_URL")
	if strings.TrimSpace(databaseURL) == "" {
		databaseURL = "postgres://media2api:media2api_dev@127.0.0.1:5432/media2api?sslmode=disable"
	}
	var tenantID, modelID, baseURL, masterKey string
	flag.StringVar(&databaseURL, "database-url", databaseURL, "PostgreSQL connection URL")
	flag.StringVar(&tenantID, "tenant-id", "", "Bootstrap Tenant ID")
	flag.StringVar(&modelID, "model-id", "image-pro", "disposable acceptance model name")
	flag.StringVar(&baseURL, "base-url", "http://fake-provider:8090/v1", "fake upstream URL visible from Compose services")
	flag.StringVar(&masterKey, "master-key", defaultMasterKey, "exactly 32-byte local-only provider master key")
	flag.Parse()
	if strings.TrimSpace(tenantID) == "" {
		fatal("--tenant-id is required")
	}
	// Bootstrap prints public IDs with resource prefixes; the database stores
	// the underlying ULID. Accept either form for the tenant ID.
	tenantID = strings.TrimPrefix(tenantID, "ten_")
	if len(masterKey) != secrets.AES256KeySize {
		fatal("--master-key must contain exactly %d bytes", secrets.AES256KeySize)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		fatal("open PostgreSQL: %v", err)
	}
	defer func() { pool.Close() }()

	tx, err := pool.Begin(ctx)
	if err != nil {
		fatal("begin acceptance seed transaction: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	publicModelID, modelRevisionID, err := seedAcceptanceModel(ctx, tx, tenantID, modelID)
	if err != nil {
		fatal("seed acceptance model: %v", err)
	}

	var channelID, credentialID, protocol, currentBaseURL string
	if err := tx.QueryRow(ctx, `
SELECT route.channel_id, credential.id, channel.protocol, COALESCE(channel.base_url, '')
FROM model_revision_routes AS route
JOIN provider_credentials AS credential
  ON credential.tenant_id = route.tenant_id
 AND credential.channel_id = route.channel_id
JOIN channels AS channel
  ON channel.tenant_id = route.tenant_id
 AND channel.id = route.channel_id
WHERE route.tenant_id = $1 AND route.model_revision_id = $2
  AND route.status = 'ACTIVE'
  AND channel.status = 'ACTIVE'
  AND credential.status = 'ACTIVE'
ORDER BY route.route_priority, route.channel_id
	LIMIT 1`, tenantID, modelRevisionID).Scan(&channelID, &credentialID, &protocol, &currentBaseURL); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			fatal("load acceptance route: %v", err)
		}
		// A fresh acceptance model has no route yet. The insertion path below
		// creates the disposable OpenAI route and credential from scratch.
		protocol = ""
	}
	if protocol != "OPENAI" {
		channelID = ulid.Make().String()
		credentialID = ulid.Make().String()
	}
	envelope, err := secrets.Seal([]byte(masterKey), "v1", []byte(`{"api_key":"media2api-acceptance"}`), []byte(tenantID+"\x00"+channelID+"\x00"+credentialID))
	if err != nil {
		fatal("seal acceptance credential: %v", err)
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if protocol != "OPENAI" {
		if _, err := tx.Exec(ctx, `INSERT INTO channels (id, tenant_id, name, protocol, base_url, max_remote_operations) VALUES ($1, $2, 'Acceptance OpenAI Upstream', 'OPENAI', $3, 16)`, channelID, tenantID, baseURL); err != nil {
			fatal("insert acceptance channel: %v", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO provider_credentials (id, tenant_id, channel_id, name, secret_envelope, key_version) VALUES ($1, $2, $3, 'Acceptance OpenAI Credential', $4, 'v1')`, credentialID, tenantID, channelID, envelope); err != nil {
			fatal("insert acceptance credential: %v", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO model_revision_routes (tenant_id, model_revision_id, channel_id, route_priority, route_weight, upstream_model_id, adapter_revision, template_revision) VALUES ($1, $2, $3, 0, 1, 'fake-image-v1', 'openai-images-v1', '')`, tenantID, modelRevisionID, channelID); err != nil {
			fatal("insert acceptance route: %v", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE model_revision_routes SET status = 'DISABLED' WHERE tenant_id = $1 AND model_revision_id = $2 AND channel_id <> $3`, tenantID, modelRevisionID, channelID); err != nil {
			fatal("disable previous acceptance routes: %v", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE channels SET status = 'DISABLED', updated_at = now() WHERE tenant_id = $1 AND id <> $2 AND id IN (SELECT channel_id FROM model_revision_routes WHERE tenant_id = $1 AND model_revision_id = $3)`, tenantID, channelID, modelRevisionID); err != nil {
			fatal("disable previous acceptance channels: %v", err)
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE channels SET base_url = $3, status = 'ACTIVE', updated_at = now() WHERE tenant_id = $1 AND id = $2`, tenantID, channelID, baseURL); err != nil {
			fatal("update acceptance channel: %v", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE provider_credentials AS credential
SET secret_envelope = $3,
    key_version = 'v1',
    status = 'ACTIVE',
    max_remote_operations = channel.max_remote_operations,
    updated_at = now()
FROM channels AS channel
WHERE credential.tenant_id = $1
  AND credential.id = $2
  AND channel.tenant_id = credential.tenant_id
  AND channel.id = credential.channel_id`, tenantID, credentialID, envelope); err != nil {
			fatal("update acceptance credential: %v", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE model_revision_routes SET upstream_model_id = 'fake-image-v1', adapter_revision = 'openai-images-v1', template_revision = '', status = 'ACTIVE' WHERE tenant_id = $1 AND model_revision_id = $2 AND channel_id = $3`, tenantID, modelRevisionID, channelID); err != nil {
			fatal("update acceptance route: %v", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		fatal("commit acceptance seed: %v", err)
	}

	encodedKey := base64.RawStdEncoding.EncodeToString([]byte(masterKey))
	result := map[string]string{
		"channel_id": channelID, "credential_id": credentialID,
		"model_revision_id":        "mr_" + modelRevisionID,
		"public_model_resource_id": "pm_" + publicModelID, "public_model_id": modelID,
		"protocol": "OPENAI", "adapter_revision": "openai-images-v1", "base_url": baseURL,
		"provider_master_key_base64": encodedKey,
		"previous_base_url":          currentBaseURL,
	}
	encoded, _ := json.MarshalIndent(result, "", "  ")
	fmt.Println(string(encoded))
}

// Demo model creation belongs in the disposable acceptance fixture, never in
// application bootstrap or ordinary local startup.
func seedAcceptanceModel(ctx context.Context, tx pgx.Tx, tenantID, name string) (string, string, error) {
	var modelID, revisionID string
	err := tx.QueryRow(ctx, `SELECT id, active_revision_id FROM public_models WHERE tenant_id = $1 AND public_id = $2`, tenantID, name).Scan(&modelID, &revisionID)
	if errors.Is(err, pgx.ErrNoRows) {
		modelID, revisionID = ulid.Make().String(), ulid.Make().String()
		if _, err = tx.Exec(ctx, `INSERT INTO public_models (id, tenant_id, public_id) VALUES ($1, $2, $3)`, modelID, tenantID, name); err != nil {
			return "", "", err
		}
		capabilities := `{"media_kind":"image","operations":["generate","edit"],"max_outputs":4,"max_inputs":4,"max_width":2048,"max_height":2048,"supports_mask":true,"allowed_aspect_ratios":["1:1","16:9","9:16","4:3","3:4"],"allowed_qualities":["standard","hd"],"allowed_provider_options":["seed"]}`
		if _, err = tx.Exec(ctx, `INSERT INTO model_revisions (id, tenant_id, public_model_id, revision, scheduling_domain_id, capabilities, partial_output_policy) VALUES ($1, $2, $3, 1, 'm2a:{img:000}', $4, 'REQUIRE_ALL')`, revisionID, tenantID, modelID, capabilities); err != nil {
			return "", "", err
		}
		if _, err = tx.Exec(ctx, `UPDATE public_models SET active_revision_id = $3 WHERE tenant_id = $1 AND id = $2`, tenantID, modelID, revisionID); err != nil {
			return "", "", err
		}
	} else if err != nil {
		return "", "", err
	}
	return modelID, revisionID, nil
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "acceptance seed failed: "+format+"\n", args...)
	os.Exit(1)
}
