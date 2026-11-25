package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestLatencyStatisticsCompletionUsesWholeWindowSuccessfulJobs(t *testing.T) {
	f := newIntegrationFixture(t)
	ctx := context.Background()
	repo, err := NewOperatorRepository(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	to := f.clock.Now().Add(2 * time.Hour).UTC().Truncate(time.Hour).Add(27 * time.Minute)
	from := to.Add(-24 * time.Hour)
	sequence := 0
	add := func(status string, terminal time.Time, duration time.Duration) {
		t.Helper()
		sequence++
		created, err := f.module.CreateJob(ctx, f.client, integrationCommand(fmt.Sprintf("latency-statistic-%03d", sequence), "completion latency sample"))
		if err != nil {
			t.Fatal(err)
		}
		jobID, err := databaseID(created.Job.ID, idPrefixJob)
		if err != nil {
			t.Fatal(err)
		}
		var terminalValue any = terminal
		if status == "QUEUED" {
			terminalValue = nil
		}
		updated := terminal
		if duration < 0 {
			updated = terminal.Add(-duration)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE jobs SET status=$2, created_at=$3, terminal_at=$4, updated_at=$5 WHERE id=$1`, jobID, status, terminal.Add(-duration), terminalValue, updated); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want controlplane.CompletionLatencySummary) {
		t.Helper()
		summary, buckets, err := repo.ReadLatencyStatistics(ctx, f.tenantID, from, to)
		if err != nil || summary != want || len(buckets) != 25 {
			t.Fatalf("summary=%+v, buckets=%d, error=%v; want %+v", summary, len(buckets), err, want)
		}
		for _, bucket := range buckets {
			if bucket.Samples != 0 || bucket.P50Ms != 0 || bucket.P95Ms != 0 {
				t.Fatalf("Job completion leaked into upstream buckets: %+v", bucket)
			}
		}
	}
	check(controlplane.CompletionLatencySummary{})
	// Include the left boundary even though submission was before the window.
	add("SUCCEEDED", from, time.Second)
	check(controlplane.CompletionLatencySummary{Samples: 1, AverageMs: 1000, P50Ms: 1000, P95Ms: 1000})
	add("SUCCEEDED", from.Add(time.Hour), 2*time.Second)
	add("SUCCEEDED", to.Add(-time.Minute), 3*time.Second)
	add("SUCCEEDED", to.Add(-time.Minute), 100*time.Second)
	add("SUCCEEDED", from.Add(-time.Microsecond), time.Hour)
	add("SUCCEEDED", to, time.Hour)
	add("SUCCEEDED", to.Add(-time.Hour), -time.Second)
	add("FAILED", to.Add(-time.Minute), time.Millisecond)
	add("CANCELED", to.Add(-time.Minute), time.Millisecond)
	add("QUEUED", to.Add(-time.Minute), time.Hour)
	// Uneven duration distributions per hour must not be averaged as percentiles.
	check(controlplane.CompletionLatencySummary{Samples: 4, AverageMs: 26500, P50Ms: 2500, P95Ms: 85450})
	other, _, err := repo.ReadLatencyStatistics(ctx, newRawULID(), from, to)
	if err != nil || other != (controlplane.CompletionLatencySummary{}) {
		t.Fatalf("other tenant summary=%+v, error=%v", other, err)
	}
}
