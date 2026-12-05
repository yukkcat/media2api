package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestChannelResponseRulesPersistenceAndFrozenAttempt(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	var channel string
	if err = f.pool.QueryRow(ctx, `SELECT id FROM channels WHERE tenant_id=$1 AND protocol='FAKE'`, f.tenantID).Scan(&channel); err != nil {
		t.Fatal(err)
	}
	initial, err := repo.GetChannelResponseRules(ctx, f.tenantID, channel)
	if err != nil || initial.Rules.Mode != "plugin" {
		t.Fatalf("initial: %+v %v", initial, err)
	}
	rules := provider.ResponseRules{Mode: "custom", SuccessCodes: "200-299,500", FailureCodes: "400-499,501-599"}
	update := controlplane.ChannelResponseRulesUpdate{TenantID: f.tenantID, ChannelID: channel, ExpectedVersion: initial.Version, Rules: rules}
	saved, err := repo.SaveChannelResponseRules(ctx, update)
	if err != nil || saved.Version != initial.Version+1 || saved.Rules != rules {
		t.Fatalf("save: %+v %v", saved, err)
	}
	if _, err = repo.SaveChannelResponseRules(ctx, update); !errors.Is(err, controlplane.ErrChannelVersionConflict) {
		t.Fatalf("stale write: %v", err)
	}
	update.ExpectedVersion = saved.Version
	unchanged, err := repo.SaveChannelResponseRules(ctx, update)
	if err != nil || unchanged.Version != saved.Version {
		t.Fatalf("no-op: %+v %v", unchanged, err)
	}
	if _, err = repo.GetChannelResponseRules(ctx, newRawULID(), channel); !errors.Is(err, controlplane.ErrChannelNotFound) {
		t.Fatalf("tenant boundary: %v", err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil {
		t.Fatal(err)
	}
	before, err := plan.ProviderExecution()
	if err != nil || before.ResponseRules != rules {
		t.Fatalf("execution snapshot: %+v %v", before.ResponseRules, err)
	}
	update.Rules = provider.ResponseRules{Mode: "plugin"}
	if _, err = repo.SaveChannelResponseRules(ctx, update); err != nil {
		t.Fatal(err)
	}
	resumed, err := f.module.Prepare(ctx, latestExecutionWork(t, f))
	if err != nil {
		t.Fatal(err)
	}
	after, err := resumed.ProviderExecution()
	if err != nil || after.ResponseRules != rules || resumed.Attempt.ID != plan.Attempt.ID {
		t.Fatal("saved policy changed an existing attempt", err)
	}
	if _, err = f.pool.Exec(ctx, `UPDATE attempts SET response_rule_snapshot='{"mode":"plugin"}' WHERE id=$1`, plan.Attempt.ID); err == nil {
		t.Fatal("attempt rule snapshot is mutable")
	}
}

func TestChannelStatisticsAndUsageAttemptFilters(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil {
		t.Fatal(err)
	}
	channelA := plan.Attempt.Route.ChannelID
	channelB, credentialB := newRawULID(), newRawULID()
	if _, err = f.pool.Exec(ctx, `INSERT INTO channels (id,tenant_id,name,protocol,max_remote_operations) VALUES ($1,$2,'Failover B','FAKE',0)`, channelB, f.tenantID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.pool.Exec(ctx, `INSERT INTO provider_credentials (id,tenant_id,channel_id,name) VALUES ($1,$2,$3,'B key')`, credentialB, f.tenantID, channelB); err != nil {
		t.Fatal(err)
	}
	to := f.now.Add(2 * time.Hour).Truncate(time.Hour).Add(27 * time.Minute)
	from := to.Add(-24 * time.Hour)
	sequence := 1
	add := func(status, channel, credential string, at *time.Time) {
		t.Helper()
		sequence++
		created := f.now
		if at != nil {
			created = at.Add(-time.Minute)
		}
		var completion any
		if status == "SUCCEEDED" {
			completion = map[string]any{}
		}
		id := newRawULID()
		cloneIntegrationAttempt(t, f.pool, f.tenantID, plan.Attempt.ID, map[string]any{
			"id": id, "sequence": sequence, "status": status, "completion": completion,
			"channel_id": channel, "credential_id": credential, "provider_idempotency_key": id,
			"created_at": created, "updated_at": created, "terminal_at": at,
		})
	}
	during := to.Add(-time.Hour)
	before := from.Add(-time.Microsecond)
	add("FAILED", channelA, plan.Attempt.Route.CredentialID, &during)
	add("REJECTED", channelA, plan.Attempt.Route.CredentialID, &from)
	add("RETRYABLE_FAILED", channelA, plan.Attempt.Route.CredentialID, &during)
	add("SUCCEEDED", channelB, credentialB, &during)
	add("SUCCEEDED", channelA, plan.Attempt.Route.CredentialID, &before)
	add("FAILED", channelA, plan.Attempt.Route.CredentialID, &to)
	add("CANCELED", channelA, plan.Attempt.Route.CredentialID, &during)
	emptyChannel := newRawULID()
	if _, err = f.pool.Exec(ctx, `INSERT INTO channels (id,tenant_id,name,protocol,max_remote_operations) VALUES ($1,$2,'Idle','FAKE',0)`, emptyChannel, f.tenantID); err != nil {
		t.Fatal(err)
	}
	stats, err := repo.ReadChannelStatistics(ctx, f.tenantID, []string{channelA, channelB}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]controlplane.ChannelStatistic{}
	for _, stat := range stats {
		counts[stat.ChannelID] = stat
	}
	if len(stats) != 2 || counts[channelA].Succeeded != 0 || counts[channelA].Failed != 3 || counts[channelB].Succeeded != 1 || counts[channelB].Failed != 0 {
		t.Fatalf("counts: %+v", stats)
	}
	for _, stat := range stats {
		layout := controlplane.StatisticsBucketLayout(from, to)
		if len(stat.Buckets) != layout.Count {
			t.Fatalf("missing hours: %+v", stat)
		}
		var succeeded, failed int64
		for i, bucket := range stat.Buckets {
			start, end := layout.Bounds(i)
			if !bucket.From.Equal(start) || !bucket.To.Equal(end) {
				t.Fatalf("bucket bounds: %+v", bucket)
			}
			succeeded += bucket.Succeeded
			failed += bucket.Failed
		}
		if succeeded != stat.Succeeded || failed != stat.Failed {
			t.Fatal("bucket totals differ from channel totals")
		}
	}
	if counts[channelA].Buckets[0].Failed != 1 || counts[channelA].Buckets[23].Failed != 2 || counts[channelB].Buckets[23].Succeeded != 1 || counts[channelA].Buckets[22].Failed != 0 {
		t.Fatalf("hour boundaries or empty bucket: %+v", stats)
	}
	idle, err := repo.ReadChannelStatistics(ctx, f.tenantID, []string{emptyChannel}, from, to)
	if err != nil || len(idle) != 1 || len(idle[0].Buckets) != 25 || idle[0].Succeeded != 0 || idle[0].Failed != 0 {
		t.Fatalf("idle channel: %+v %v", idle, err)
	}
	foreign, err := repo.ReadChannelStatistics(ctx, newRawULID(), []string{channelA, channelB}, from, to)
	if err != nil || len(foreign) != 0 {
		t.Fatalf("tenant leak: %+v %v", foreign, err)
	}
	// A failed and B succeeded: the request is still one successful usage row.
	if _, err = f.pool.Exec(ctx, `UPDATE jobs SET status='SUCCEEDED',terminal_at=$2,updated_at=$2,created_at=$3 WHERE id=$1`, f.jobID, during, from.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	var modelID string
	if err := f.pool.QueryRow(ctx, `SELECT public_model_id FROM jobs WHERE id=$1`, f.jobID).Scan(&modelID); err != nil {
		t.Fatal(err)
	}
	modelStats, err := repo.ReadModelStatistics(ctx, f.tenantID, []string{modelID}, from, to)
	if err != nil || len(modelStats) != 1 || len(modelStats[0].Buckets) != 25 || modelStats[0].Succeeded != 1 || modelStats[0].Buckets[23].Succeeded != 1 {
		t.Fatalf("model calendar buckets: %+v, error=%v", modelStats, err)
	}
	// Advancing a rolling range inside the same hour keeps completed bucket
	// boundaries and membership stable, while the exact left boundary moves.
	shifted, err := repo.ReadModelStatistics(ctx, f.tenantID, []string{modelID}, from.Add(5*time.Minute), to.Add(5*time.Minute))
	if err != nil || len(shifted) != 1 || shifted[0].Buckets[23] != modelStats[0].Buckets[23] {
		t.Fatalf("completed model bucket changed on refresh: %+v, error=%v", shifted, err)
	}
	dailyFrom := from.Add(-6 * 24 * time.Hour)
	dailyLayout := controlplane.StatisticsBucketLayout(dailyFrom, to)
	dailyChannels, err := repo.ReadChannelStatistics(ctx, f.tenantID, []string{channelA}, dailyFrom, to)
	if err != nil || len(dailyChannels) != 1 || len(dailyChannels[0].Buckets) != 8 {
		t.Fatalf("daily channels: %+v, error=%v", dailyChannels, err)
	}
	dailyModels, err := repo.ReadModelStatistics(ctx, f.tenantID, []string{modelID}, dailyFrom, to)
	if err != nil || len(dailyModels) != 1 || len(dailyModels[0].Buckets) != 8 || dailyModels[0].Succeeded != 1 {
		t.Fatalf("daily models: %+v, error=%v", dailyModels, err)
	}
	_, dailyLatency, err := repo.ReadLatencyStatistics(ctx, f.tenantID, dailyFrom, to)
	if err != nil || len(dailyLatency) != 8 {
		t.Fatalf("daily latency: %+v, error=%v", dailyLatency, err)
	}
	for i := 0; i < dailyLayout.Count; i++ {
		start, end := dailyLayout.Bounds(i)
		channelBucket, modelBucket, latencyBucket := dailyChannels[0].Buckets[i], dailyModels[0].Buckets[i], dailyLatency[i]
		if !channelBucket.From.Equal(start) || !channelBucket.To.Equal(end) || !modelBucket.From.Equal(start) || !modelBucket.To.Equal(end) || !latencyBucket.From.Equal(start) || !latencyBucket.To.Equal(end) {
			t.Fatalf("daily bucket %d did not share Shanghai midnight boundaries", i)
		}
	}
	catalog, err := controlplane.NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		channel, outcome string
		want             int
	}{{channelA, "failure", 1}, {channelA, "success", 0}, {channelB, "success", 1}, {channelB, "failure", 0}} {
		page, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 20}, ChannelID: "chn_" + tc.channel, ChannelOutcome: tc.outcome, From: &from, To: &to})
		if err != nil || len(page.Data) != tc.want {
			t.Fatalf("%s/%s: %+v %v", tc.channel, tc.outcome, page, err)
		}
		if tc.want == 1 && page.Data[0].Status != "SUCCEEDED" {
			t.Fatal("channel outcome filter changed job outcome")
		}
	}
}

func TestChannelStatisticsLatencyUsesCompletedSuccessfulAttempts(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil {
		t.Fatal(err)
	}
	to := f.now.Add(2 * time.Hour).Truncate(time.Hour).Add(45 * time.Minute)
	from := to.Add(-24 * time.Hour)
	sequence := 1
	add := func(status string, submitted, terminal *time.Time) {
		t.Helper()
		sequence++
		if terminal == nil {
			t.Fatal("terminal time is required")
		}
		created := terminal.Add(-time.Minute)
		if submitted != nil && submitted.Before(created) {
			created = submitted.Add(-time.Minute)
		}
		_, err := f.pool.Exec(ctx, `
INSERT INTO attempts (
    id,
    tenant_id,
    job_id,
    sequence,
    status,
    version,
    channel_id,
    credential_id,
    protocol,
    upstream_model_id,
    adapter_revision,
    template_revision,
    max_channel_remote_operations,
    provider_idempotency_key,
    completion,
    submitted_at,
    terminal_at,
    created_at,
    updated_at
)
SELECT
    $1,
    a.tenant_id,
    a.job_id,
    $2,
    $3,
    a.version,
    a.channel_id,
    a.credential_id,
    a.protocol,
    a.upstream_model_id,
    a.adapter_revision,
    a.template_revision,
    a.max_channel_remote_operations,
    $1,
    CASE WHEN $3::text = 'SUCCEEDED' THEN '{}'::jsonb ELSE NULL END,
    $6,
    $5,
    $4,
    $5
FROM attempts AS a
WHERE a.id = $7`, newRawULID(), sequence, status, created, *terminal, submitted, plan.Attempt.ID)
		if err != nil {
			t.Fatalf("insert %s: %v", status, err)
		}
	}
	terminal := func(offset time.Duration) *time.Time {
		value := to.Add(-offset)
		return &value
	}
	duration := func(end *time.Time, milliseconds int) *time.Time {
		value := end.Add(-time.Duration(milliseconds) * time.Millisecond)
		return &value
	}
	// The terminal time places this asynchronous-style completion in the last
	// bucket, while the submitted time is much earlier.
	last := terminal(30 * time.Minute)
	add("SUCCEEDED", duration(last, 100), last)
	second := terminal(2 * time.Hour)
	add("SUCCEEDED", duration(second, 200), second)
	third := terminal(3*time.Hour + 15*time.Minute)
	add("SUCCEEDED", duration(third, 300), third)
	fourth := terminal(4*time.Hour + 15*time.Minute)
	add("SUCCEEDED", duration(fourth, 400), fourth)
	// These terminal attempts are counted as successful calls, but are not
	// latency samples because the request boundary is incomplete or invalid.
	missingSubmitted := terminal(5 * time.Hour)
	add("SUCCEEDED", nil, missingSubmitted)
	invalidOrder := terminal(6 * time.Hour)
	afterInvalidOrder := invalidOrder.Add(time.Second)
	add("SUCCEEDED", &afterInvalidOrder, invalidOrder)
	failed := terminal(7 * time.Hour)
	add("FAILED", duration(failed, 50), failed)

	stats, err := repo.ReadChannelStatistics(ctx, f.tenantID, []string{plan.Attempt.Route.ChannelID}, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats) != 1 {
		t.Fatalf("stats=%+v", stats)
	}
	stat := stats[0]
	if stat.Succeeded != 6 || stat.Failed != 1 {
		t.Fatalf("outcomes=%+v", stat)
	}
	if stat.LatencySamples != 4 || stat.LatencyP50Ms != 250 || stat.LatencyP95Ms != 385 {
		t.Fatalf("latency=%+v", stat)
	}
	if stat.Buckets[24].Succeeded != 1 {
		t.Fatalf("completion bucket=%+v", stat.Buckets[24])
	}
	completion, buckets, err := repo.ReadLatencyStatistics(ctx, f.tenantID, from, to)
	if err != nil || completion.Samples != 0 || len(buckets) != 25 || buckets[24].Samples != 1 {
		t.Fatalf("unfinished Job completion=%+v, buckets=%+v, error=%v", completion, buckets, err)
	}
	completedAt := to.Add(-time.Minute)
	if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status='SUCCEEDED', created_at=$2, terminal_at=$3, updated_at=$3 WHERE id=$1`, f.jobID, completedAt.Add(-10*time.Hour), completedAt); err != nil {
		t.Fatal(err)
	}
	completion, _, err = repo.ReadLatencyStatistics(ctx, f.tenantID, from, to)
	if err != nil || completion.Samples != 1 || completion.AverageMs != 36_000_000 || completion.P50Ms != 36_000_000 || completion.P95Ms != 36_000_000 {
		t.Fatalf("Job counted more than once across attempts or lost queue/storage time: %+v, error=%v", completion, err)
	}
}

func TestChannelCustomResponseRulesStatisticsAndUsageFilters(t *testing.T) {
	f := newExecutionIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	exchangeRepo, err := NewUsageProviderHTTPExchangeRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := f.module.Prepare(ctx, f.work)
	if err != nil {
		t.Fatal(err)
	}
	channelID := plan.Attempt.Route.ChannelID
	var modelID string
	if err := f.pool.QueryRow(ctx, `SELECT public_model_id FROM jobs WHERE id = $1`, f.jobID).Scan(&modelID); err != nil {
		t.Fatal(err)
	}

	to := f.now.Add(2 * time.Hour).Truncate(time.Hour).Add(30 * time.Minute)
	from := to.Add(-24 * time.Hour)
	during := to.Add(-20 * time.Minute)
	submitted := during.Add(-150 * time.Millisecond)

	addJobAttempt := func(jobStatus, attemptStatus string, failure map[string]any, httpStatus *int) string {
		t.Helper()
		jobID := newRawULID()
		requestID := newRawULID()
		_, err := f.pool.Exec(ctx, `
INSERT INTO jobs
SELECT (jsonb_populate_record(NULL::jobs, to_jsonb(source) || jsonb_build_object(
    'id', $2::text,
    'request_id', $3::text,
    'idempotency_key', NULL,
    'status', $4::text,
    'created_at', $5::timestamptz,
    'updated_at', $6::timestamptz,
    'terminal_at', $6::timestamptz
))).*
FROM jobs AS source
WHERE source.tenant_id = $1 AND source.id = $7`,
			f.tenantID, jobID, requestID, jobStatus, submitted.Add(-time.Second), during, f.jobID)
		if err != nil {
			t.Fatalf("clone job %s: %v", jobStatus, err)
		}
		attemptID := newRawULID()
		var completion any
		if attemptStatus == "SUCCEEDED" {
			completion = map[string]any{}
		}
		cloneIntegrationAttempt(t, f.pool, f.tenantID, plan.Attempt.ID, map[string]any{
			"id":                       attemptID,
			"job_id":                   jobID,
			"sequence":                 1,
			"status":                   attemptStatus,
			"failure":                  failure,
			"completion":               completion,
			"provider_idempotency_key": attemptID,
			"created_at":               submitted.Add(-500 * time.Millisecond),
			"submitted_at":             submitted,
			"updated_at":               during,
			"terminal_at":              during,
		})
		if httpStatus != nil {
			if err := exchangeRepo.RecordProviderHTTPExchange(ctx, provider.ProviderHTTPExchange{
				TenantID:          f.tenantID,
				JobID:             jobID,
				AttemptID:         attemptID,
				RequestID:         "req_" + newRawULID(),
				Operation:         "submit",
				Method:            "POST",
				Path:              "/v1/images/generations",
				RequestHeaders:    map[string]string{},
				RequestBodyState:  "empty",
				ResponseStatus:    httpStatus,
				ResponseHeaders:   map[string]string{},
				ResponseBodyState: "empty",
				CreatedAt:         during,
			}); err != nil {
				t.Fatalf("record exchange %d: %v", *httpStatus, err)
			}
		}
		return jobID
	}

	status200, status201, status400, status401, status500 := 200, 201, 400, 401, 500
	addJobAttempt("SUCCEEDED", "SUCCEEDED", nil, &status200)
	addJobAttempt("SUCCEEDED", "SUCCEEDED", nil, &status201)
	// Upstream HTTP 400 error (e.g. invalid prompt / content safety rejection).
	addJobAttempt("FAILED", "REJECTED", map[string]any{
		"class": "invalid_request", "code": "http_400", "message": "bad prompt",
		"retry": "none", "liability": "none", "stage": "response_completed",
		"upstream_status": 400, "public_status": 400, "public_message": "bad prompt",
	}, &status400)
	// Pre-send capability rejection (client 400 parameter mismatch, no upstream HTTP status).
	addJobAttempt("FAILED", "REJECTED", map[string]any{
		"class": "invalid_request", "code": "unsupported_size", "message": "unsupported size",
		"retry": "none", "liability": "none", "stage": "before_request_write",
	}, nil)

	// Under default plugin mode: 2 succeeded (200, 201) and 2 failed (both 400s).
	stats, err := repo.ReadChannelStatistics(ctx, f.tenantID, []string{channelID}, from, to)
	if err != nil || len(stats) != 1 || stats[0].Succeeded != 2 || stats[0].Failed != 2 {
		t.Fatalf("plugin mode stats: %+v, err=%v", stats, err)
	}

	// Switch channel statistics rules to custom: 200-299 success, 401-599 failure (excluding 400).
	initial, err := repo.GetChannelResponseRules(ctx, f.tenantID, channelID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := repo.SaveChannelResponseRules(ctx, controlplane.ChannelResponseRulesUpdate{
		TenantID:        f.tenantID,
		ChannelID:       channelID,
		ExpectedVersion: initial.Version,
		Rules:           provider.ResponseRules{Mode: "custom", SuccessCodes: "200-299", FailureCodes: "401-599"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Historical 400 attempts immediately recalculate to 0 failed (100% success rate).
	stats, err = repo.ReadChannelStatistics(ctx, f.tenantID, []string{channelID}, from, to)
	if err != nil || len(stats) != 1 || stats[0].Succeeded != 2 || stats[0].Failed != 0 {
		t.Fatalf("custom 401-599 stats should exclude 400: %+v, err=%v", stats, err)
	}
	modelStats, err := repo.ReadModelStatistics(ctx, f.tenantID, []string{modelID}, from, to)
	if err != nil || len(modelStats) != 1 || modelStats[0].Succeeded != 2 || modelStats[0].Failed != 0 {
		t.Fatalf("model stats should exclude custom-ignored 400 jobs: %+v, err=%v", modelStats, err)
	}

	catalog, err := controlplane.NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	failedLogs, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{
		ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 20},
		ChannelID:         "chn_" + channelID,
		ChannelOutcome:    "failure",
		From:              &from,
		To:                &to,
	})
	if err != nil || len(failedLogs.Data) != 0 {
		t.Fatalf("failure drilldown should exclude 400 under 401-599: %+v, err=%v", failedLogs, err)
	}
	allChannelLogs, err := catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{
		ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 20},
		ChannelID:         "chn_" + channelID,
		From:              &from,
		To:                &to,
	})
	if err != nil || len(allChannelLogs.Data) < 4 {
		t.Fatalf("raw usage log filter without channel_outcome must retain 400 audit rows: %+v, err=%v", allChannelLogs, err)
	}

	// Real channel failures (401, 500, transport timeout, async 200 task failure) still count as failed.
	addJobAttempt("FAILED", "REJECTED", map[string]any{
		"class": "authentication", "code": "http_401", "message": "invalid key",
		"retry": "none", "liability": "none", "stage": "response_completed", "upstream_status": 401,
	}, &status401)
	addJobAttempt("FAILED", "FAILED", map[string]any{
		"class": "provider", "code": "http_500", "message": "upstream error",
		"retry": "none", "liability": "possible", "stage": "response_completed", "upstream_status": 500,
	}, &status500)
	addJobAttempt("FAILED", "FAILED", map[string]any{
		"class": "transport", "code": "timeout", "message": "provider exchange timed out",
		"retry": "none", "liability": "possible", "stage": "request_write_started",
	}, nil)
	addJobAttempt("FAILED", "FAILED", map[string]any{
		"class": "provider", "code": "provider_task_failed", "message": "provider task failed",
		"retry": "none", "liability": "confirmed", "stage": "response_completed", "upstream_status": 200,
	}, &status200)

	stats, err = repo.ReadChannelStatistics(ctx, f.tenantID, []string{channelID}, from, to)
	if err != nil || len(stats) != 1 || stats[0].Succeeded != 2 || stats[0].Failed != 4 {
		t.Fatalf("custom 401-599 stats with real channel failures: %+v, err=%v", stats, err)
	}
	failedLogs, err = catalog.ListUsageLogs(ctx, controlplane.UsageLogPageRequest{
		ScopedPageRequest: controlplane.ScopedPageRequest{TenantID: f.client.TenantID, Limit: 20},
		ChannelID:         "chn_" + channelID,
		ChannelOutcome:    "failure",
		From:              &from,
		To:                &to,
	})
	if err != nil || len(failedLogs.Data) != 4 {
		t.Fatalf("failure drilldown count mismatch: got %d, want 4 (err=%v)", len(failedLogs.Data), err)
	}

	// Narrowing success_codes to 200 excludes the 201 exchange from succeeded and latency samples.
	if _, err := repo.SaveChannelResponseRules(ctx, controlplane.ChannelResponseRulesUpdate{
		TenantID:        f.tenantID,
		ChannelID:       channelID,
		ExpectedVersion: saved.Version,
		Rules:           provider.ResponseRules{Mode: "custom", SuccessCodes: "200", FailureCodes: "401-599"},
	}); err != nil {
		t.Fatal(err)
	}
	stats, err = repo.ReadChannelStatistics(ctx, f.tenantID, []string{channelID}, from, to)
	if err != nil || len(stats) != 1 || stats[0].Succeeded != 1 || stats[0].LatencySamples != 1 || stats[0].Failed != 4 {
		t.Fatalf("narrowed custom success_codes=200 stats: %+v, err=%v", stats, err)
	}
}
