package postgres

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/scheduling"
)

func TestPostgresOutboxRecoversExhaustedTransientDelivery(t *testing.T) {
	for _, scenario := range []string{"projection", "expired_lease"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			ctx := context.Background()
			if _, err := fixture.module.CreateJob(ctx, fixture.client, integrationCommand("recover-outbox-0001", "recover queued image")); err != nil {
				t.Fatal(err)
			}
			repository, err := NewOutboxRepository(fixture.pool)
			if err != nil {
				t.Fatal(err)
			}
			request := scheduling.ClaimRequest{
				Owner: "scheduler-recovery", Domain: "m2a:{img:000}", BatchSize: 1,
				Lease: time.Minute, MaxAttempts: 1, RecoveryDelay: time.Hour,
			}
			first, err := repository.Claim(ctx, request)
			if err != nil || len(first) != 1 {
				t.Fatalf("initial Claim = %+v, error %v", first, err)
			}
			if scenario == "projection" {
				err = repository.Reject(ctx, scheduling.RejectRequest{
					Owner: request.Owner, OutboxID: first[0].OutboxID,
					ErrorCode: "redis_projection_retryable", RetryAfter: time.Millisecond, MaxAttempts: 1,
				})
			} else {
				_, err = fixture.pool.Exec(ctx, `UPDATE outbox_events SET lease_expires_at = clock_timestamp() - interval '1 second' WHERE id = $1`, first[0].OutboxID)
			}
			if err != nil {
				t.Fatal(err)
			}
			if early, err := repository.Claim(ctx, request); err != nil || len(early) != 0 {
				t.Fatalf("claim before recovery cooldown = %+v, error %v", early, err)
			}
			request.RecoveryDelay = time.Millisecond
			time.Sleep(10 * time.Millisecond)
			recovered, err := repository.Claim(ctx, request)
			if err != nil || len(recovered) != 1 {
				t.Fatalf("claim after transient failure recovery = %+v, error %v", recovered, err)
			}
			if recovered[0].OutboxID != first[0].OutboxID || recovered[0].JobVersion != first[0].JobVersion ||
				recovered[0].AttemptCount != 1 || !bytes.Equal(recovered[0].Payload, first[0].Payload) {
				t.Fatalf("recovery changed durable work identity: %+v -> %+v", first[0], recovered[0])
			}
			if err := repository.Acknowledge(ctx, request.Owner, []string{recovered[0].OutboxID}); err != nil {
				t.Fatal(err)
			}
			var jobs, attempts, outboxes int
			if err := fixture.pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM jobs), (SELECT count(*) FROM attempts), (SELECT count(*) FROM outbox_events)`).Scan(&jobs, &attempts, &outboxes); err != nil {
				t.Fatal(err)
			}
			if jobs != 1 || attempts != 0 || outboxes != 1 {
				t.Fatalf("recovery created paid facts: Jobs=%d Attempts=%d Outboxes=%d", jobs, attempts, outboxes)
			}
		})
	}
}

func TestPostgresOutboxRecoveryDoesNotReplayUnsafeOrObsoleteWork(t *testing.T) {
	for _, scenario := range []string{"terminal_error", "legacy_ambiguous_error", "terminal_job", "superseded_version", "other_domain"} {
		t.Run(scenario, func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			ctx := context.Background()
			if _, err := fixture.module.CreateJob(ctx, fixture.client, integrationCommand("unsafe-outbox-0001", "do not replay")); err != nil {
				t.Fatal(err)
			}
			repository, err := NewOutboxRepository(fixture.pool)
			if err != nil {
				t.Fatal(err)
			}
			request := scheduling.ClaimRequest{Owner: "scheduler-safe-recovery", Domain: "m2a:{img:000}", BatchSize: 1, Lease: time.Minute, MaxAttempts: 1, RecoveryDelay: time.Millisecond}
			first, err := repository.Claim(ctx, request)
			if err != nil || len(first) != 1 {
				t.Fatalf("initial Claim = %+v, error %v", first, err)
			}
			code := "redis_projection_retryable"
			switch scenario {
			case "terminal_error":
				code = "redis_projection_terminal"
			case "legacy_ambiguous_error":
				code = "redis_projection_failed"
			}
			if err := repository.Reject(ctx, scheduling.RejectRequest{Owner: request.Owner, OutboxID: first[0].OutboxID, ErrorCode: code, RetryAfter: time.Millisecond, MaxAttempts: 1, Terminal: scenario == "terminal_error"}); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "terminal_job":
				_, err = fixture.pool.Exec(ctx, `UPDATE jobs SET status = 'CANCELED', terminal_at = clock_timestamp(), updated_at = clock_timestamp()`)
			case "superseded_version":
				_, err = fixture.pool.Exec(ctx, `UPDATE jobs SET version = version + 1`)
			case "other_domain":
				request.Domain = "m2a:{img:001}"
			}
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
			if recovered, err := repository.Claim(ctx, request); err != nil || len(recovered) != 0 {
				t.Fatalf("unsafe recovery = %+v, error %v", recovered, err)
			}
			var status string
			if err := fixture.pool.QueryRow(ctx, `SELECT status FROM outbox_events WHERE id = $1`, first[0].OutboxID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "FAILED" {
				t.Fatalf("unsafe Outbox changed status to %s", status)
			}
		})
	}
}
