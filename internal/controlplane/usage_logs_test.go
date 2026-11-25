package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type usageRepositoryStub struct {
	catalogRepositoryStub
	query             UsageLogQuery
	rows              []UsageLogRecord
	detail            UsageLogDetailRecord
	tenant, job       string
	artifactTenant    string
	artifactJobs      []string
	managedImagesOnly bool
	artifacts         map[string][]UsageArtifact
	deleteTenant      string
	deleteItems       []UsageArtifactIdentity
	deleteCount       int
	deleteError       error
}

func (stub *usageRepositoryStub) ListUsageLogs(_ context.Context, query UsageLogQuery) ([]UsageLogRecord, error) {
	stub.query = query
	return stub.rows, nil
}
func (stub *usageRepositoryStub) GetUsageLog(_ context.Context, tenant, job string) (UsageLogDetailRecord, error) {
	stub.tenant, stub.job = tenant, job
	return stub.detail, nil
}
func (stub *usageRepositoryStub) ListUsageArtifacts(_ context.Context, tenant string, jobs []string, managedImagesOnly bool) (map[string][]UsageArtifact, error) {
	stub.artifactTenant, stub.artifactJobs = tenant, append([]string(nil), jobs...)
	stub.managedImagesOnly = managedImagesOnly
	return stub.artifacts, nil
}
func (stub *usageRepositoryStub) DeleteUsageArtifacts(_ context.Context, tenant string, artifacts []UsageArtifactIdentity) (int, error) {
	stub.deleteTenant = tenant
	stub.deleteItems = append([]UsageArtifactIdentity(nil), artifacts...)
	return stub.deleteCount, stub.deleteError
}
func usageTestRow(identity string) UsageLogRecord {
	return UsageLogRecord{ID: identity, TenantID: testTenantULID, ClientKeyID: testFirstResourceULID, RequestID: testExtraResourceULID, MediaKind: "image", Operation: "edit", Status: "RUNNING", CreatedAt: time.Unix(100, 0), UpdatedAt: time.Unix(101, 0)}
}

func TestUsageFiltersAndPaginationReachRepository(t *testing.T) {
	repo := &usageRepositoryStub{rows: []UsageLogRecord{usageTestRow(testNextResourceULID), usageTestRow(testFirstResourceULID)}}
	catalog, _ := NewCatalog(repo)
	from, to := time.Unix(10, 0), time.Unix(200, 0)
	page, err := catalog.ListUsageLogs(context.Background(), UsageLogPageRequest{ScopedPageRequest: ScopedPageRequest{TenantID: "ten_" + testTenantULID, Limit: 1, After: "job_" + testExtraResourceULID}, Search: " cat ", Status: "active", Model: " model ", ChannelID: "chn_" + testFirstResourceULID, ClientKeyID: "ck_" + testNextResourceULID, From: &from, To: &to, ManagedImagesOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Data) != 1 || page.NextAfter != "job_"+testNextResourceULID || page.Data[0].RequestID != "req_"+testExtraResourceULID || page.Data[0].Operation != "edit" {
		t.Fatalf("page=%+v", page)
	}
	query := repo.query
	if !query.ManagedImagesOnly || query.Limit != 2 || query.AfterID != testExtraResourceULID || query.TenantID != testTenantULID || query.Search != "cat" || query.Model != "model" || query.ChannelID != testFirstResourceULID || query.ClientKeyID != testNextResourceULID || len(query.Statuses) != 11 || !query.From.Equal(from) || !query.To.Equal(to) {
		t.Fatalf("query=%+v", query)
	}
}

func TestUsageListIncludesArtifactsForVisiblePageOnly(t *testing.T) {
	repo := &usageRepositoryStub{
		rows:      []UsageLogRecord{usageTestRow(testNextResourceULID), usageTestRow(testFirstResourceULID)},
		artifacts: map[string][]UsageArtifact{testNextResourceULID: {{ID: testExtraResourceULID, MediaType: "image/png"}}},
	}
	catalog, _ := NewCatalog(repo)
	page, err := catalog.ListUsageLogs(context.Background(), UsageLogPageRequest{
		ScopedPageRequest: ScopedPageRequest{TenantID: "ten_" + testTenantULID, Limit: 1}, IncludeArtifacts: true, ManagedImagesOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !repo.managedImagesOnly || repo.artifactTenant != testTenantULID || len(repo.artifactJobs) != 1 || repo.artifactJobs[0] != testNextResourceULID {
		t.Fatalf("batch projection included records outside the page: tenant=%s jobs=%v", repo.artifactTenant, repo.artifactJobs)
	}
	if len(page.Data) != 1 || len(page.Data[0].Artifacts) != 1 || page.Data[0].Artifacts[0].ID != "art_"+testExtraResourceULID {
		t.Fatalf("artifact projection=%+v", page)
	}
	if repo.artifacts[testNextResourceULID][0].ID != testExtraResourceULID {
		t.Fatal("projection mutated repository artifact identity")
	}
}

func TestDeleteUsageArtifactsDecodesExactTenantScopedPairs(t *testing.T) {
	repo := &usageRepositoryStub{deleteCount: 2}
	catalog, _ := NewCatalog(repo)
	queued, err := catalog.DeleteUsageArtifacts(context.Background(), UsageArtifactDeleteRequest{
		TenantID: "ten_" + testTenantULID,
		Artifacts: []UsageArtifactIdentity{
			{JobID: "job_" + testNextResourceULID, ArtifactID: "art_" + testFirstResourceULID},
			{JobID: "job_" + testExtraResourceULID, ArtifactID: "art_" + testNextResourceULID},
		},
	})
	if err != nil || queued != 2 {
		t.Fatalf("queued=%d err=%v", queued, err)
	}
	if repo.deleteTenant != testTenantULID || len(repo.deleteItems) != 2 || repo.deleteItems[0] != (UsageArtifactIdentity{JobID: testNextResourceULID, ArtifactID: testFirstResourceULID}) {
		t.Fatalf("tenant=%q items=%+v", repo.deleteTenant, repo.deleteItems)
	}
}

func TestDeleteUsageArtifactsRejectsInvalidOrDuplicatePairs(t *testing.T) {
	repo := &usageRepositoryStub{}
	catalog, _ := NewCatalog(repo)
	for _, request := range []UsageArtifactDeleteRequest{
		{TenantID: "ten_" + testTenantULID},
		{TenantID: "ten_" + testTenantULID, Artifacts: []UsageArtifactIdentity{{JobID: "job_" + testNextResourceULID, ArtifactID: "att_" + testFirstResourceULID}}},
		{TenantID: "ten_" + testTenantULID, Artifacts: []UsageArtifactIdentity{
			{JobID: "job_" + testNextResourceULID, ArtifactID: "art_" + testFirstResourceULID},
			{JobID: "job_" + testNextResourceULID, ArtifactID: "art_" + testFirstResourceULID},
		}},
	} {
		if _, err := catalog.DeleteUsageArtifacts(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("request %+v error=%v, want invalid argument", request, err)
		}
	}
	if repo.deleteTenant != "" {
		t.Fatalf("repository called for invalid request: %+v", repo.deleteItems)
	}
}

func TestUsageFiltersRejectInvalidBoundaries(t *testing.T) {
	now := time.Now()
	for _, request := range []UsageLogPageRequest{{Status: "NOT_REAL"}, {Search: strings.Repeat("x", 257)}, {Model: strings.Repeat("x", 129)}, {ChannelID: "ck_" + testFirstResourceULID}, {ClientKeyID: "chn_" + testFirstResourceULID}, {From: &now, To: &now}} {
		if _, err := normalizeUsageFilters(request); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("filter %+v error=%v", request, err)
		}
	}
}

func TestUsageDetailScopesIdentityAndRedactsProviderErrors(t *testing.T) {
	repo := &usageRepositoryStub{detail: UsageLogDetailRecord{UsageLogRecord: usageTestRow(testNextResourceULID), Prompt: "user prompt", Attempts: []UsageAttempt{{ID: testFirstResourceULID, ChannelID: testExtraResourceULID, ErrorMessage: `failed {"api_key":"hidden-key"} Bearer hidden-token https://host/file?secret=hidden-url data:image/png;base64,hidden-image sk-hidden123`, ProviderRequestID: "provider-123", UpstreamStatus: 429, FailureClass: "rate_limited", RetryScope: "new_attempt_any_route", ProviderLiability: "none"}}, Artifacts: []UsageArtifact{{ID: testExtraResourceULID}}}}
	catalog, _ := NewCatalog(repo)
	result, err := catalog.GetUsageLog(context.Background(), UsageLogDetailRequest{TenantID: "ten_" + testTenantULID, JobID: "job_" + testNextResourceULID})
	if err != nil {
		t.Fatal(err)
	}
	if repo.tenant != testTenantULID || repo.job != testNextResourceULID || result.Prompt != "user prompt" || result.Attempts[0].ID != "att_"+testFirstResourceULID || result.Artifacts[0].ID != "art_"+testExtraResourceULID {
		t.Fatalf("detail=%+v", result)
	}
	if strings.Contains(result.Attempts[0].ErrorMessage, "hidden") || result.Attempts[0].ProviderRequestID != "provider-123" || result.Attempts[0].UpstreamStatus != 429 || result.Attempts[0].FailureClass != "rate_limited" || result.Attempts[0].RetryScope != "new_attempt_any_route" {
		t.Fatalf("unredacted detail=%+v", result.Attempts[0])
	}
	// Verify rejection before attempts can be exposed from an incorrectly scoped store.
	repo.detail.TenantID = testOtherTenantULID
	if _, err := catalog.GetUsageLog(context.Background(), UsageLogDetailRequest{TenantID: "ten_" + testTenantULID, JobID: "job_" + testNextResourceULID}); err == nil {
		t.Fatal("accepted cross-tenant record")
	}
	repo.detail.TenantID = testTenantULID
	repo.detail.ID = testExtraResourceULID
	if _, err := catalog.GetUsageLog(context.Background(), UsageLogDetailRequest{TenantID: "ten_" + testTenantULID, JobID: "job_" + testNextResourceULID}); err == nil {
		t.Fatal("accepted different job")
	}
}

func TestUsageSafeTextKeepsBoundedUnicode(t *testing.T) {
	if got := safeUsageText(strings.Repeat("图", 5000), 2048); len([]rune(got)) != 2049 {
		t.Fatalf("unbounded error length=%d", len([]rune(got)))
	}
}

func TestUsageDetailIncludesOnlyProjectedPersistedImageContracts(t *testing.T) {
	repo := &usageRepositoryStub{detail: UsageLogDetailRecord{UsageLogRecord: usageTestRow(testNextResourceULID), ImageRequest: usageImageRequest("draw a cat api_key=hidden")}}
	catalog, _ := NewCatalog(repo)
	result, err := catalog.GetUsageLog(context.Background(), UsageLogDetailRequest{TenantID: "ten_" + testTenantULID, JobID: "job_" + testNextResourceULID})
	if err != nil || result.ImageRequest == nil || result.ImageResult != nil || strings.Contains(result.ImageRequest.Body, "hidden") || !strings.Contains(result.ImageRequest.Body, "draw a cat") {
		t.Fatalf("contract projection = %+v, %v", result, err)
	}
	if !strings.Contains(string(repo.detail.ImageRequest), "hidden") {
		t.Fatal("usage reader modified persisted contract data")
	}
}

func TestUsageFailedFilterIncludesUserCancellation(t *testing.T) {
	query, err := normalizeUsageFilters(UsageLogPageRequest{Status: "FAILED"})
	if err != nil || len(query.Statuses) != 2 || query.Statuses[0] != "FAILED" || query.Statuses[1] != "CANCELED" {
		t.Fatalf("failed filter = %+v, %v", query, err)
	}
}
