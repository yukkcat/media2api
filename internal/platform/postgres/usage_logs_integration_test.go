package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/artifactcleanup"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestPostgresUsageHTTPExchangeRoundTrip(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	exchanges, err := NewUsageHTTPExchangeRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	requestID := "req_" + ulid.Make().String()
	item := clienthttp.HTTPExchange{
		TenantID: f.tenantID, JobID: f.jobID, RequestID: requestID, Method: "POST",
		Path: "/v1/jobs/job_" + f.jobID, Status: 202,
		RequestContentType: "application/json", RequestHeaders: map[string]string{"Content-Type": "application/json", "X-Request-Id": "client-123"},
		RequestBody: `{"model":"image-pro","prompt":"draw a blue bird"}`, RequestBodyState: "complete",
		ContentType: "application/json",
		Headers:     map[string]string{"Content-Type": "application/json"}, Body: `{"id":"job_` + f.jobID + `"}`,
		BodyState: "complete", CreatedAt: f.now,
	}
	if err := exchanges.Record(ctx, item); err != nil {
		t.Fatal(err)
	}
	repository, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := controlplane.NewCatalog(repository)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: "job_" + f.jobID})
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Exchanges) != 1 || detail.Exchanges[0].RequestID != requestID || detail.Exchanges[0].Body != item.Body || detail.Exchanges[0].BodyState != "complete" || detail.Exchanges[0].Status != item.Status ||
		detail.Exchanges[0].RequestContentType != item.RequestContentType || detail.Exchanges[0].RequestBodyState != item.RequestBodyState || detail.Exchanges[0].RequestBody != item.RequestBody || detail.Exchanges[0].RequestHeaders["X-Request-Id"] != "client-123" {
		t.Fatalf("persisted exchanges = %+v", detail.Exchanges)
	}
	if err := exchanges.Record(ctx, item); err != nil {
		t.Fatal(err)
	}
	detail, err = catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: "job_" + f.jobID})
	if err != nil || len(detail.Exchanges) != 1 {
		t.Fatalf("duplicate HTTP exchange changed detail: exchanges=%+v err=%v", detail.Exchanges, err)
	}
}

func TestPostgresUsageHTTPExchangeCaptureUsesAuthenticatedTenant(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	authenticator, err := NewClientKeyAuthenticator(f.pool, f.pepper)
	if err != nil {
		t.Fatal(err)
	}
	authenticate, err := clienthttp.BearerAuthentication(authenticator, nil, func(writer http.ResponseWriter, _ *http.Request, _ clienthttp.AuthFailure) {
		writer.WriteHeader(http.StatusUnauthorized)
	})
	if err != nil {
		t.Fatal(err)
	}
	exchanges, err := NewUsageHTTPExchangeRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	var captured clienthttp.HTTPExchange
	var recordErr error
	wireBody := `{"data":[{"url":"https://cdn.example.test/result.png"}]}`
	handler := clienthttp.CaptureHTTPExchanges(authenticate(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		principal, ok := clienthttp.Principal(request.Context())
		if !ok || principal.TenantID != f.client.TenantID {
			t.Errorf("authenticated principal = %+v, present=%t", principal, ok)
		}
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("X-Media2API-Job-ID", "job_"+f.jobID)
		_, _ = writer.Write([]byte(wireBody))
	})), func(ctx context.Context, exchange clienthttp.HTTPExchange) error {
		captured = exchange
		recordErr = exchanges.Record(ctx, exchange)
		return recordErr
	}, nil)
	request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
	request.Header.Set("Authorization", "Bearer "+f.clientToken)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != wireBody {
		t.Fatalf("captured response changed: status=%d body=%q", response.Code, response.Body.String())
	}
	if captured.TenantID != f.client.TenantID || captured.JobID != f.jobID || recordErr != nil {
		t.Fatalf("authenticated HTTP exchange = %+v, record error=%v", captured, recordErr)
	}
	var tenantID, body, bodyState string
	if err := f.pool.QueryRow(ctx, `
		SELECT tenant_id, response_body, response_body_state
		FROM operator_usage_http_exchanges
		WHERE request_id = $1`, captured.RequestID).Scan(&tenantID, &body, &bodyState); err != nil {
		t.Fatalf("read captured authenticated HTTP exchange: %v", err)
	}
	if tenantID != f.tenantID || body != captured.Body || bodyState != "complete" {
		t.Fatalf("stored HTTP exchange = tenant:%q body:%q state:%q", tenantID, body, bodyState)
	}
}

func TestPostgresUsageProviderHTTPExchangeRoundTrip(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil || plan.Attempt == nil {
		t.Fatalf("Prepare() = %+v, %v", plan, err)
	}
	repository, err := NewUsageProviderHTTPExchangeRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	status := 200
	item := provider.ProviderHTTPExchange{
		TenantID: f.tenantID, JobID: f.jobID, AttemptID: plan.Attempt.ID,
		RequestID: "req_" + ulid.Make().String(), Operation: "submit", Method: "POST", Path: "/v1/images/generations",
		RequestContentType: "application/json", RequestHeaders: map[string]string{"Content-Type": "application/json"},
		RequestBody: `{"model":"fake-image-v1"}`, RequestBodyState: "complete",
		ResponseStatus: &status, ResponseContentType: "application/json", ResponseHeaders: map[string]string{"Content-Type": "application/json"},
		ResponseBody: `{"data":[]}`, ResponseBodyState: "complete", CreatedAt: f.now,
	}
	if err := repository.RecordProviderHTTPExchange(ctx, item); err != nil {
		t.Fatal(err)
	}
	operatorRepository, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := controlplane.NewCatalog(operatorRepository)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: "job_" + f.jobID})
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.ProviderExchanges) != 1 {
		t.Fatalf("provider exchanges = %+v", detail.ProviderExchanges)
	}
	got := detail.ProviderExchanges[0]
	if got.RequestID != item.RequestID || got.Operation != item.Operation || got.RequestBody != item.RequestBody ||
		got.ResponseBody != item.ResponseBody || got.ResponseStatus == nil || *got.ResponseStatus != status ||
		got.AttemptID != "att_"+plan.Attempt.ID {
		t.Fatalf("provider exchange = %+v, want %+v", got, item)
	}
	if err := repository.RecordProviderHTTPExchange(ctx, item); err != nil {
		t.Fatal(err)
	}
	detail, err = catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: "job_" + f.jobID})
	if err != nil || len(detail.ProviderExchanges) != 1 {
		t.Fatalf("duplicate provider exchange changed detail: exchanges=%+v err=%v", detail.ProviderExchanges, err)
	}
}

func TestPostgresUsageArtifactOwnershipAndRetention(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	artifactID := ulid.Make().String()
	objectKey := "usage-output/" + artifactID
	insertCleanupIntegrationArtifact(t, f.integrationFixture, artifactID, objectKey, time.Now().Add(time.Hour), time.Now())
	checksum := sha256.Sum256([]byte("image bytes"))
	if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET kind='OUTPUT', job_id=$1, size_bytes=11, checksum_sha256=$2 WHERE id=$3`, f.jobID, checksum[:], artifactID); err != nil {
		t.Fatal(err)
	}
	assertFound := func(want bool) {
		t.Helper()
		got, err := repo.FindUsageArtifact(ctx, f.tenantID, f.jobID, artifactID)
		if want {
			if err != nil || got.Store != "local" || got.ObjectKey != objectKey || got.MediaType != "image/png" || got.SizeBytes != 11 || got.ChecksumSHA256 != checksum {
				t.Fatalf("artifact=%+v err=%v", got, err)
			}
			return
		}
		if !errors.Is(err, controlplane.ErrUsageArtifactNotFound) {
			t.Fatalf("artifact=%+v err=%v, want not found", got, err)
		}
	}
	assertFound(true)
	for name, scope := range map[string][3]string{
		"other tenant":   {ulid.Make().String(), f.jobID, artifactID},
		"other job":      {f.tenantID, ulid.Make().String(), artifactID},
		"other artifact": {f.tenantID, f.jobID, ulid.Make().String()},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := repo.FindUsageArtifact(ctx, scope[0], scope[1], scope[2]); !errors.Is(err, controlplane.ErrUsageArtifactNotFound) {
				t.Fatalf("error=%v, want not found", err)
			}
		})
	}
	for _, test := range []struct {
		name, setSQL, restoreSQL string
	}{
		{"input", `UPDATE artifacts SET kind='INPUT' WHERE id=$1`, `UPDATE artifacts SET kind='OUTPUT' WHERE id=$1`},
		{"not available", `UPDATE artifacts SET content_status='QUARANTINED' WHERE id=$1`, `UPDATE artifacts SET content_status='AVAILABLE' WHERE id=$1`},
		{"deleting", `UPDATE artifacts SET retention_status='DELETING' WHERE id=$1`, `UPDATE artifacts SET retention_status='RETAINED' WHERE id=$1`},
		{"expired", `UPDATE artifacts SET expires_at=clock_timestamp()-interval '1 second' WHERE id=$1`, `UPDATE artifacts SET expires_at=clock_timestamp()+interval '1 hour' WHERE id=$1`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := f.pool.Exec(ctx, test.setSQL, artifactID); err != nil {
				t.Fatal(err)
			}
			assertFound(false)
			if _, err := f.pool.Exec(ctx, test.restoreSQL, artifactID); err != nil {
				t.Fatal(err)
			}
			assertFound(true)
		})
	}
}

func TestPostgresUsageExternalPreviewOnlyAcceptedOutputs(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := t.Context()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil || plan.Attempt == nil {
		t.Fatalf("prepare attempt: %v", err)
	}
	prior, last := plan.Attempt.ID, ulid.Make().String()
	cloneIntegrationAttempt(t, f.pool, f.tenantID, prior, map[string]any{"id": last, "sequence": 2, "provider_idempotency_key": "usage-final"})
	obsolete, accepted, managed := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
	for index, id := range []string{obsolete, accepted} {
		if _, err := f.pool.Exec(ctx, `INSERT INTO public_image_links(id,tenant_id,job_id,attempt_id,position,url,media_type,created_at)
			VALUES($1,$2,$3,$4,$5,$6,'image/png',$7)`, id, f.tenantID, f.jobID, prior, index, "https://images.example/"+id+"?key=private", f.now); err != nil {
			t.Fatal(err)
		}
	}
	insertCleanupIntegrationArtifact(t, f.integrationFixture, managed, "usage-preview-"+managed, f.now.Add(time.Hour), f.now)
	if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET kind='OUTPUT',job_id=$1 WHERE id=$2`, f.jobID, managed); err != nil {
		t.Fatal(err)
	}
	setCompletion := func(attempt, doc string) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, `UPDATE attempts SET status='SUCCEEDED',terminal_at=$2,completion=$3::jsonb WHERE id=$1`, attempt, f.now, doc); err != nil {
			t.Fatal(err)
		}
	}
	setCompletion(prior, fmt.Sprintf(`{"result":{"artifacts":[{"artifact_id":"%s","external":true}]}}`, obsolete))
	setCompletion(last, fmt.Sprintf(`{"result":{"artifacts":[{"artifact_id":"%s"},{"artifact_id":"%s","external":true}]}}`, managed, accepted))
	if _, err := repo.FindUsageArtifact(ctx, f.tenantID, f.jobID, accepted); !errors.Is(err, controlplane.ErrUsageArtifactNotFound) {
		t.Fatalf("unfinished job exposed external output: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status='SUCCEEDED', terminal_at=$2 WHERE id=$1`, f.jobID, f.now); err != nil {
		t.Fatal(err)
	}
	detail, err := repo.GetUsageLog(ctx, f.tenantID, f.jobID)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := repo.ListUsageArtifacts(ctx, f.tenantID, []string{f.jobID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if detail.ArtifactCount != 2 {
		t.Fatalf("usage row output count = %d, want 2", detail.ArtifactCount)
	}
	for _, outputs := range [][]controlplane.UsageArtifact{detail.Artifacts, batch[f.jobID]} {
		if len(outputs) != 2 || outputs[0].ID != managed || outputs[1].ID != accepted ||
			outputs[1].ContentStatus != "EXTERNAL" || outputs[1].RetentionStatus != "UNMANAGED" || outputs[1].MediaType != "image/png" || outputs[1].SizeBytes != nil {
			t.Fatalf("unexpected preview metadata/order: %+v", outputs)
		}
	}
	for _, scoped := range [][3]string{{f.tenantID, f.jobID, obsolete}, {f.tenantID, ulid.Make().String(), accepted}, {ulid.Make().String(), f.jobID, accepted}} {
		if _, err := repo.FindUsageArtifact(ctx, scoped[0], scoped[1], scoped[2]); !errors.Is(err, controlplane.ErrUsageArtifactNotFound) {
			t.Fatalf("unauthorized external output lookup: %v", err)
		}
	}
	img, err := repo.FindUsageArtifact(ctx, f.tenantID, f.jobID, accepted)
	if err != nil || img.ExternalURL != "https://images.example/"+accepted+"?key=private" || img.MediaType != "image/png" || img.Store != "" {
		t.Fatalf("accepted external preview not found: %v", err)
	}
}

func TestPostgresUsageArtifactRemovalHandlesManagedAndExternalImages(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := t.Context()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := controlplane.NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil || plan.Attempt == nil {
		t.Fatalf("prepare attempt: %v", err)
	}
	managedA, managedB, external := ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
	for _, artifactID := range []string{managedA, managedB} {
		insertCleanupIntegrationArtifact(t, f.integrationFixture, artifactID, "usage-delete-"+artifactID, f.now.Add(time.Hour), f.now)
		if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET kind='OUTPUT',job_id=$1 WHERE id=$2`, f.jobID, artifactID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.pool.Exec(ctx, `INSERT INTO public_image_links(id,tenant_id,job_id,attempt_id,position,url,media_type,created_at)
		VALUES($1,$2,$3,$4,2,$5,'image/png',$6)`, external, f.tenantID, f.jobID, plan.Attempt.ID, "https://images.example/"+external, f.now); err != nil {
		t.Fatal(err)
	}
	completion := fmt.Sprintf(`{"result":{"artifacts":[{"artifact_id":"%s"},{"artifact_id":"%s"},{"artifact_id":"%s","external":true}]}}`, managedA, managedB, external)
	if _, err := f.pool.Exec(ctx, `UPDATE attempts SET status='SUCCEEDED',terminal_at=$2,completion=$3::jsonb WHERE id=$1`, plan.Attempt.ID, f.now, completion); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status='SUCCEEDED',terminal_at=$2,updated_at=$2 WHERE id=$1`, f.jobID, f.now); err != nil {
		t.Fatal(err)
	}
	request := func(ids ...string) controlplane.UsageArtifactDeleteRequest {
		items := make([]controlplane.UsageArtifactIdentity, 0, len(ids))
		for _, id := range ids {
			items = append(items, controlplane.UsageArtifactIdentity{JobID: "job_" + f.jobID, ArtifactID: "art_" + id})
		}
		return controlplane.UsageArtifactDeleteRequest{TenantID: f.client.TenantID, Artifacts: items}
	}
	removed, err := catalog.DeleteUsageArtifacts(ctx, request(managedA, external))
	if err != nil || removed != 2 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	var status string
	if err := f.pool.QueryRow(ctx, `SELECT retention_status FROM artifacts WHERE tenant_id=$1 AND id=$2`, f.tenantID, managedA).Scan(&status); err != nil || status != "DELETE_PENDING" {
		t.Fatalf("managed artifact status=%q err=%v, want DELETE_PENDING", status, err)
	}
	var remainingLinks int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM public_image_links WHERE tenant_id=$1 AND id=$2`, f.tenantID, external).Scan(&remainingLinks); err != nil || remainingLinks != 0 {
		t.Fatalf("external link rows=%d err=%v, want removed metadata", remainingLinks, err)
	}
	for _, withURLs := range []bool{false, true} {
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		projected, err := mergePublicImageLinks(ctx, tx, postgresdb.GetClientJobRow{
			ID: f.jobID, TenantID: f.tenantID,
			AttemptCompletion: []byte(completion),
		}, []jobcontrol.Artifact{{ID: "art_" + managedA}, {ID: "art_" + managedB}}, withURLs)
		_ = tx.Rollback(ctx)
		if err != nil || len(projected) != 2 || projected[0].ID != "art_"+managedA || projected[1].ID != "art_"+managedB {
			t.Fatalf("project outputs withURLs=%t after external removal: outputs=%+v err=%v", withURLs, projected, err)
		}
	}
	removed, err = catalog.DeleteUsageArtifacts(ctx, request(managedB))
	if err != nil || removed != 1 {
		t.Fatalf("removed=%d err=%v", removed, err)
	}
	for _, id := range []string{managedA, managedB} {
		if err := f.pool.QueryRow(ctx, `SELECT retention_status FROM artifacts WHERE tenant_id=$1 AND id=$2`, f.tenantID, id).Scan(&status); err != nil || status != "DELETE_PENDING" {
			t.Fatalf("artifact %s status=%q err=%v, want DELETE_PENDING", id, status, err)
		}
	}
	cleanup, err := NewArtifactCleanupRepository(f.pool, ArtifactCleanupRepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	candidates, err := cleanup.Discover(ctx, artifactcleanup.DiscoverRequest{EligibleBefore: f.now.Add(-time.Hour), Limit: 100})
	if err != nil {
		t.Fatalf("discover requested deletions: %v", err)
	}
	found := map[string]bool{}
	for _, candidate := range candidates {
		found[candidate.ArtifactID] = true
	}
	if !found[managedA] || !found[managedB] || found[external] {
		t.Fatalf("cleanup candidates=%+v, want only the two selected managed images", candidates)
	}
}

func TestPostgresUsageArtifactBatchProjectionBoundsAndFilters(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	outputIDs := make(map[string]struct{}, 101)
	for index := 0; index < 101; index++ {
		artifactID := ulid.Make().String()
		insertCleanupIntegrationArtifact(t, f.integrationFixture, artifactID, "batch-output-"+artifactID, f.now.Add(time.Hour), f.now)
		checksum := sha256.Sum256([]byte(fmt.Sprintf("batch-output-%03d", index)))
		if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET kind='OUTPUT', job_id=$1, size_bytes=$2, checksum_sha256=$3 WHERE id=$4`, f.jobID, int64(len(checksum)), checksum[:], artifactID); err != nil {
			t.Fatal(err)
		}
		outputIDs[artifactID] = struct{}{}
	}
	inputID := ulid.Make().String()
	insertCleanupIntegrationArtifact(t, f.integrationFixture, inputID, "batch-input-"+inputID, f.now.Add(time.Hour), f.now)
	if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET job_id=$1 WHERE id=$2`, f.jobID, inputID); err != nil {
		t.Fatal(err)
	}

	otherJob := ulid.Make().String()
	projected, err := repo.ListUsageArtifacts(ctx, f.tenantID, []string{f.jobID, otherJob}, false)
	if err != nil {
		t.Fatal(err)
	}
	rows := projected[f.jobID]
	if len(rows) != 100 {
		t.Fatalf("batch projection returned %d rows, want per-job bound 100", len(rows))
	}
	for _, row := range rows {
		if row.ID == inputID {
			t.Fatal("batch projection included an INPUT artifact")
		}
		if _, ok := outputIDs[row.ID]; !ok {
			t.Fatalf("batch projection returned unexpected artifact %q", row.ID)
		}
	}
	if len(projected[otherJob]) != 0 {
		t.Fatalf("batch projection leaked rows for a missing job: %+v", projected[otherJob])
	}
	foreign, err := repo.ListUsageArtifacts(ctx, "ten_"+ulid.Make().String(), []string{f.jobID}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign) != 0 {
		t.Fatalf("batch projection crossed tenant boundary: %+v", foreign)
	}
}

func TestPostgresUsageLogsFilterPageAndDetail(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := controlplane.NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Attempt == nil {
		t.Fatal("missing prepared attempt")
	}
	// More than one internal attempt must still be a single visible usage row.
	var attemptID, channelID string
	if err := f.pool.QueryRow(ctx, `SELECT id,channel_id FROM attempts WHERE job_id=$1`, f.jobID).Scan(&attemptID, &channelID); err != nil {
		t.Fatal(err)
	}
	cloneIntegrationAttempt(t, f.pool, f.tenantID, attemptID, map[string]any{
		"id": ulid.Make().String(), "sequence": 2, "provider_idempotency_key": "usage-retry",
		"failure": map[string]any{"code": "provider_error", "message": "rejected api_key=hidden-secret https://example.test/image?token=secret"},
	})
	artifactID := ulid.Make().String()
	insertCleanupIntegrationArtifact(t, f.integrationFixture, artifactID, "private-storage-key", f.now.Add(time.Hour), f.now)
	if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET kind='OUTPUT',job_id=$1,metadata='{"secret":"private-metadata"}'::jsonb WHERE id=$2`, f.jobID, artifactID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET canonical_request=canonical_request || '{"operation":"edit","native_request":{"body":"data:image/png;base64,private-base64"}}'::jsonb WHERE id=$1`, f.jobID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := f.integrationFixture.module.CreateJob(ctx, f.client, integrationCommand(fmt.Sprintf("usage-new-%04d", i), "other prompt")); err != nil {
			t.Fatal(err)
		}
	}
	scope := controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 2}
	first, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope})
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Data) != 2 || first.NextAfter == "" || first.Data[0].ID <= first.Data[1].ID || first.Data[0].ChannelID != nil {
		t.Fatalf("first page=%+v", first)
	}
	scope.After = first.NextAfter
	second, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope})
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Data) != 2 || second.NextAfter != "" || second.Data[0].ID >= first.Data[1].ID || second.Data[1].ID != "job_"+f.jobID {
		t.Fatalf("second page=%+v", second)
	}
	scope.After = ""
	scope.Limit = 1
	for name, filter := range map[string]controlplane.UsageLogPageRequest{
		"channel": {ChannelID: "chn_" + channelID}, "status": {Status: "RUNNING"}, "search": {Search: "job_" + f.jobID},
	} {
		t.Run(name, func(t *testing.T) {
			filter.ScopedPageRequest = scope
			result, err := catalog.ListUsageLogs(ctx, filter)
			if err != nil || len(result.Data) != 1 || result.Data[0].ID != "job_"+f.jobID {
				t.Fatalf("filter result=%+v err=%v", result, err)
			}
		})
	}
	matching, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope, Model: "image-pro", ClientKeyID: f.client.ClientKeyID})
	if err != nil || len(matching.Data) != 1 {
		t.Fatalf("model/key filters=%+v err=%v", matching, err)
	}
	empty, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope, Model: "missing"})
	if err != nil || len(empty.Data) != 0 {
		t.Fatalf("missing model=%+v err=%v", empty, err)
	}
	from, to := f.now.Add(24*time.Hour), f.now.Add(25*time.Hour)
	empty, err = catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope, From: &from, To: &to})
	if err != nil || len(empty.Data) != 0 {
		t.Fatalf("time filter=%+v err=%v", empty, err)
	}
	// Upper boundary is exclusive and lower boundary inclusive.
	created := second.Data[1].CreatedAt
	end := created.Add(time.Microsecond)
	matching, err = catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope, Search: "job_" + f.jobID, From: &created, To: &end})
	if err != nil || len(matching.Data) != 1 {
		t.Fatalf("inclusive start=%+v err=%v", matching, err)
	}
	start := created.Add(-time.Second)
	empty, err = catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: scope, Search: "job_" + f.jobID, From: &start, To: &created})
	if err != nil || len(empty.Data) != 0 {
		t.Fatalf("exclusive end=%+v err=%v", empty, err)
	}
	detail, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: "job_" + f.jobID})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Operation != "edit" || detail.Prompt != "durable execution image" || len(detail.Attempts) != 2 || len(detail.Artifacts) != 1 || detail.ArtifactCount != 1 || detail.Attempts[1].Sequence != 2 {
		t.Fatalf("detail=%+v", detail)
	}
	serialized, _ := json.Marshal(detail)
	for _, private := range []string{"hidden-secret", "private-base64", "private-storage-key", "private-metadata", "token=secret"} {
		if strings.Contains(string(serialized), private) {
			t.Fatalf("detail leaks %q", private)
		}
	}
	if !strings.Contains(string(serialized), "https://example.test/image?token=[redacted]") {
		t.Fatalf("detail lost sanitized URL endpoint: %s", string(serialized))
	}
	if _, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: "ten_" + ulid.Make().String(), JobID: "job_" + f.jobID}); !errors.Is(err, controlplane.ErrUsageLogNotFound) {
		t.Fatalf("cross tenant detail error=%v", err)
	}
	// Input preparation can fail before an Attempt exists; keep that failure visible.
	inputID := ulid.Make().String()
	insertCleanupIntegrationArtifact(t, f.integrationFixture, inputID, "private-input-key", f.now.Add(time.Hour), f.now)
	newJobID := strings.TrimPrefix(first.Data[0].ID, "job_")
	if _, err := f.pool.Exec(ctx, `INSERT INTO input_artifact_preparations (tenant_id,job_id,artifact_id,role,position,source_url,status,attempt_count,next_attempt_at,last_error_code,last_error_message,created_at,updated_at) VALUES ($1,$2,$3,'INPUT',0,'https://example.test/private','FAILED',1,$4,'input_download_failed','download failed https://example.test/private?token=hidden',$4,$4)`, f.tenantID, newJobID, inputID, f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status='FAILED',terminal_at=$2,updated_at=$2 WHERE id=$1`, newJobID, f.now); err != nil {
		t.Fatal(err)
	}
	inputDetail, err := catalog.GetUsageLog(ctx, controlplane.UsageLogDetailRequest{TenantID: f.client.TenantID, JobID: first.Data[0].ID})
	if err != nil || len(inputDetail.Attempts) != 0 || inputDetail.ErrorCode != "input_download_failed" || strings.Contains(inputDetail.ErrorMessage, "hidden") || !strings.Contains(inputDetail.ErrorMessage, "download failed") {
		t.Fatalf("pre-call failure=%+v err=%v", inputDetail, err)
	}
}

func TestPostgresUsageLogHideIsTenantScopedIdempotentAndReversibleForMedia(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := controlplane.NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	jobID := "job_" + f.jobID
	list := func(includeHidden bool) []controlplane.UsageLog {
		t.Helper()
		page, listErr := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{
			ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 20},
			IncludeHidden:     includeHidden,
		})
		if listErr != nil {
			t.Fatal(listErr)
		}
		return page.Data
	}
	if rows := list(false); len(rows) != 1 || rows[0].ID != jobID {
		t.Fatalf("initial visible rows=%+v", rows)
	}
	hidden, err := catalog.HideUsageLogs(ctx, controlplane.UsageLogHideRequest{TenantID: f.client.TenantID, JobIDs: []string{jobID, jobID}})
	if err != nil || hidden != 1 {
		t.Fatalf("first hide count=%d err=%v", hidden, err)
	}
	if hidden, err = catalog.HideUsageLogs(ctx, controlplane.UsageLogHideRequest{TenantID: f.client.TenantID, JobIDs: []string{jobID}}); err != nil || hidden != 0 {
		t.Fatalf("repeat hide count=%d err=%v, want idempotent zero", hidden, err)
	}
	if rows := list(false); len(rows) != 0 {
		t.Fatalf("hidden row remained in ordinary list=%+v", rows)
	}
	if rows := list(true); len(rows) != 1 || rows[0].ID != jobID {
		t.Fatalf("include_hidden rows=%+v", rows)
	}
	foreignTenant, err := controlplane.EncodeID(ulid.Make().String(), controlplane.IDTenant)
	if err != nil {
		t.Fatal(err)
	}
	if hidden, err = catalog.HideUsageLogs(ctx, controlplane.UsageLogHideRequest{TenantID: foreignTenant, JobIDs: []string{jobID}}); err != nil || hidden != 0 {
		t.Fatalf("cross-tenant hide count=%d err=%v", hidden, err)
	}
	if _, err := catalog.HideUsageLogs(ctx, controlplane.UsageLogHideRequest{TenantID: f.client.TenantID, JobIDs: []string{"not-a-job"}}); !errors.Is(err, controlplane.ErrInvalidArgument) {
		t.Fatalf("invalid job id error=%v, want invalid argument", err)
	}
}

func TestPostgresManagedImagesFilterPrecedesPaginationAndBoundsProjection(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := t.Context()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := controlplane.NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	validUntil := time.Now().Add(24 * time.Hour)
	addImage := func(jobID, status, mediaType string, expiresAt time.Time) string {
		t.Helper()
		id := ulid.Make().String()
		insertCleanupIntegrationArtifact(t, f.integrationFixture, id, "managed-library-"+id, expiresAt, f.now)
		if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET kind='OUTPUT',job_id=$1,retention_status=$2,media_type=$3 WHERE id=$4`, jobID, status, mediaType, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	setSucceeded := func(jobID string) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status='SUCCEEDED',terminal_at=$2 WHERE id=$1`, jobID, f.now); err != nil {
			t.Fatal(err)
		}
	}
	newJob := func(label string) string {
		t.Helper()
		created, err := f.integrationFixture.module.CreateJob(ctx, f.client, integrationCommand("managed-library-"+label, label))
		if err != nil {
			t.Fatal(err)
		}
		id, err := databaseID(created.Job.ID, idPrefixJob)
		if err != nil {
			t.Fatal(err)
		}
		setSucceeded(id)
		return id
	}
	setSucceeded(f.jobID)
	retained := addImage(f.jobID, "RETAINED", "image/png", validUntil)
	second := newJob("second-valid")
	secondImage := addImage(second, "RETAINED", "image/webp", validUntil)
	// The media library manages saved files even when they are not referenced
	// by the final completion. Permanent retention must still allow removal.
	if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET expires_at=NULL WHERE id=$1`, secondImage); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []struct {
		name, status, mediaType string
		expiry                  time.Time
	}{
		{"pending-delete", "DELETE_PENDING", "image/png", validUntil},
		{"deleted", "DELETED", "image/png", validUntil},
		{"expired", "RETAINED", "image/png", time.Now().Add(-time.Hour)},
		{"other-kind", "RETAINED", "video/mp4", validUntil},
	} {
		addImage(newJob(invalid.name), invalid.status, invalid.mediaType, invalid.expiry)
	}
	newJob("empty")
	request := controlplane.UsageLogPageRequest{
		ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 1},
		IncludeArtifacts:  true, IncludeHidden: true, ManagedImagesOnly: true,
	}
	first, err := catalog.ListUsageLogs(ctx, request)
	if err != nil || len(first.Data) != 1 || first.Data[0].ID != "job_"+second || first.NextAfter == "" || len(first.Data[0].Artifacts) != 1 || first.Data[0].Artifacts[0].ID != "art_"+secondImage {
		t.Fatalf("first managed page=%+v err=%v", first, err)
	}
	request.After = first.NextAfter
	last, err := catalog.ListUsageLogs(ctx, request)
	if err != nil || len(last.Data) != 1 || last.Data[0].ID != "job_"+f.jobID || last.NextAfter != "" || len(last.Data[0].Artifacts) != 1 || last.Data[0].Artifacts[0].ID != "art_"+retained {
		t.Fatalf("last managed page=%+v err=%v", last, err)
	}
	removed, err := catalog.DeleteUsageArtifacts(ctx, controlplane.UsageArtifactDeleteRequest{
		TenantID:  f.client.TenantID,
		Artifacts: []controlplane.UsageArtifactIdentity{{JobID: "job_" + second, ArtifactID: "art_" + secondImage}},
	})
	if err != nil || removed != 1 {
		t.Fatalf("remove listed image outside final completion: removed=%d err=%v", removed, err)
	}
	request.After = ""
	afterDelete, err := catalog.ListUsageLogs(ctx, request)
	if err != nil || len(afterDelete.Data) != 1 || afterDelete.Data[0].ID != "job_"+f.jobID || afterDelete.NextAfter != "" {
		t.Fatalf("deleted image left an empty task page=%+v err=%v", afterDelete, err)
	}

	// Invalid outputs must not fill the per-Job metadata bound before the one
	// retained image is projected.
	for index := 0; index < 101; index++ {
		addImage(f.jobID, "DELETE_PENDING", "image/png", validUntil)
	}
	projected, err := repo.ListUsageArtifacts(ctx, f.tenantID, []string{f.jobID}, true)
	if err != nil || len(projected[f.jobID]) != 1 || projected[f.jobID][0].ID != retained {
		t.Fatalf("managed projection=%+v err=%v", projected, err)
	}
	foreign, err := repo.ListUsageLogs(ctx, controlplane.UsageLogQuery{ListQuery: controlplane.ListQuery{TenantID: ulid.Make().String(), Limit: 10}, ManagedImagesOnly: true})
	if err != nil || len(foreign) != 0 {
		t.Fatalf("managed filter crossed tenant boundary=%+v err=%v", foreign, err)
	}
}

func TestPostgresUsageArtifactRemovalRejectsInvalidBatchWithoutPartialDeletion(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := t.Context()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	active, err := f.integrationFixture.module.CreateJob(ctx, f.client, integrationCommand("delete-active-job", "active"))
	if err != nil {
		t.Fatal(err)
	}
	activeJob, err := databaseID(active.Job.ID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	addImage := func(jobID, kind string) string {
		t.Helper()
		id := ulid.Make().String()
		insertCleanupIntegrationArtifact(t, f.integrationFixture, id, "delete-batch-"+id, f.now.Add(time.Hour), f.now)
		if _, err := f.pool.Exec(ctx, `UPDATE artifacts SET job_id=$1,kind=$2 WHERE id=$3`, jobID, kind, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	retained := addImage(f.jobID, "OUTPUT")
	activeImage := addImage(activeJob, "OUTPUT")
	inputImage := addImage(f.jobID, "INPUT")
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status='SUCCEEDED',terminal_at=$2 WHERE id=$1`, f.jobID, f.now); err != nil {
		t.Fatal(err)
	}
	valid := controlplane.UsageArtifactIdentity{JobID: f.jobID, ArtifactID: retained}
	for _, tc := range []struct {
		name, tenant string
		items        []controlplane.UsageArtifactIdentity
	}{
		{"active job", f.tenantID, []controlplane.UsageArtifactIdentity{valid, {JobID: activeJob, ArtifactID: activeImage}}},
		{"wrong job", f.tenantID, []controlplane.UsageArtifactIdentity{valid, {JobID: f.jobID, ArtifactID: activeImage}}},
		{"input image", f.tenantID, []controlplane.UsageArtifactIdentity{valid, {JobID: f.jobID, ArtifactID: inputImage}}},
		{"wrong tenant", ulid.Make().String(), []controlplane.UsageArtifactIdentity{valid}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			removed, err := repo.DeleteUsageArtifacts(ctx, tc.tenant, tc.items)
			if removed != 0 || !errors.Is(err, controlplane.ErrUsageArtifactConflict) {
				t.Fatalf("invalid deletion: removed=%d err=%v", removed, err)
			}
			var changed int
			if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM artifacts WHERE id=ANY($1::text[]) AND retention_status <> 'RETAINED'`, []string{retained, activeImage, inputImage}).Scan(&changed); err != nil || changed != 0 {
				t.Fatalf("invalid batch changed %d artifacts: %v", changed, err)
			}
		})
	}
}
