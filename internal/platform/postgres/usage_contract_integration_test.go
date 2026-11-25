package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestPostgresUsageContractsReadPersistedLatestAttemptOnly(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, _ := controlplane.NewCatalog(repo)
	read := func() controlplane.UsageLogDetail {
		t.Helper()
		detail, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: "job_" + f.jobID})
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	if got := read(); got.ImageRequest != nil || got.ImageResult != nil {
		t.Fatal("legacy job unexpectedly contains synthesized image contracts")
	}
	request := json.RawMessage(`{"schema_version":"` + imagecontract.RequestVersion + `","kind":"image","operation":"generate","model":"image-pro","messages":[{"role":"user","parts":[{"type":"text","text":"persisted request"}]}],"output":{"count":{"mode":"exact","value":1}},"native_request":{"body":"hidden-native"},"extensions":[{"namespace":"vendor.test","version":"1","value":{"anything":"hidden-secret"}}]}`)
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET canonical_request=jsonb_set(canonical_request,'{image_contract}',$2::jsonb) WHERE tenant_id=$1 AND id=$3`, f.tenantID, request, f.jobID); err != nil {
		t.Fatal(err)
	}
	got := read()
	if got.ImageRequest == nil || got.ImageResult != nil || !strings.Contains(got.ImageRequest.Body, "persisted request") || strings.Contains(got.ImageRequest.Body, "hidden-") {
		t.Fatalf("persisted request = %+v", got)
	}
	// Prepare before modifying the test fixture's contract: execution validates
	// strict persisted contracts while this read path must hide unknown fields.
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET canonical_request=canonical_request-'image_contract' WHERE tenant_id=$1 AND id=$2`, f.tenantID, f.jobID); err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil || plan.Attempt == nil {
		t.Fatalf("prepare attempt = %+v, %v", plan, err)
	}
	var attemptID string
	if err := f.pool.QueryRow(ctx, `SELECT id FROM attempts WHERE tenant_id=$1 AND job_id=$2 ORDER BY sequence DESC LIMIT 1`, f.tenantID, f.jobID).Scan(&attemptID); err != nil {
		t.Fatal(err)
	}
	completion := json.RawMessage(`{"result":{"image_contract":{"schema_version":"` + imagecontract.ResultVersion + `","kind":"image","outcome":"complete","groups":[{"id":"final","kind":"final","parts":[{"type":"text","text":"persisted result"}]}]},"native_response":{"body":"hidden-completion"}},"manifest":{"secret":"hidden-manifest"}}`)
	if _, err := f.pool.Exec(ctx, `UPDATE attempts SET status='SUCCEEDED',completion=$3::jsonb,terminal_at=created_at WHERE tenant_id=$1 AND id=$2`, f.tenantID, attemptID, completion); err != nil {
		t.Fatal(err)
	}
	got = read()
	if got.ImageResult == nil || !strings.Contains(got.ImageResult.Body, "persisted result") || strings.Contains(got.ImageResult.Body, "hidden-") {
		t.Fatalf("persisted result = %+v", got.ImageResult)
	}
	// A newer attempt without a result must not display the old attempt's result.
	cloneIntegrationAttempt(t, f.pool, f.tenantID, attemptID, map[string]any{
		"id": ulid.Make().String(), "sequence": 2, "provider_idempotency_key": "usage-contract-retry",
		"status": "SUBMITTING", "terminal_at": nil, "completion": nil,
	})
	if got := read(); got.ImageResult != nil {
		t.Fatalf("stale result exposed for new attempt: %+v", got.ImageResult)
	}
	if _, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: "ten_" + ulid.Make().String(), JobID: "job_" + f.jobID}); !errors.Is(err, controlplane.ErrUsageLogNotFound) {
		t.Fatalf("cross-tenant projection error = %v", err)
	}
}
