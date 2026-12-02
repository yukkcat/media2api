package postgres

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/egress"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/inputprep"
	localstore "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/scheduling"
)

// Exercise the same durable rows, download transport, publisher and bound
// provider reader together. Unit tests with handcrafted destination keys cannot
// catch Intake accidentally assigning the private staging key as a destination.
func TestPostgresRemoteInputLifecyclePublishesBeforeProviderRead(t *testing.T) {
	for _, failFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "first_attempt", true: "after_retry"}[failFirst], func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			content := ingressPNG(t, 3, 2)
			failures := 0
			if failFirst {
				failures = 1
			}
			fetcher, sourceURL, fetchCalls := newRemoteInputLifecycleFetcher(t, content, failures)
			command := inputPreparationIntegrationCommand("input-lifecycle-0001", 1)
			command.InputPreparations[0].SourceURL = sourceURL
			created, err := fixture.module.CreateJob(t.Context(), fixture.client, command)
			if err != nil {
				t.Fatalf("CreateJob() error = %v", err)
			}
			jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
			artifactID := mustDatabaseID(t, created.Job.CanonicalRequest.Inputs[0].ArtifactID, idPrefixArtifact)
			store, err := localstore.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			resolver, err := NewInputArtifactResolver(fixture.pool, InputArtifactResolverConfig{
				StoreName: "local", Store: store, Clock: fixture.clock,
			})
			if err != nil {
				t.Fatal(err)
			}
			snapshot := resolverSnapshot("OPENAI")
			snapshot.TenantID, snapshot.JobID = fixture.tenantID, jobID
			snapshot.Request = created.Job.CanonicalRequest
			reference := created.Job.CanonicalRequest.Inputs[0]
			if _, err := resolver.Open(t.Context(), snapshot, reference); !errors.Is(err, ErrInputArtifactUnavailable) {
				t.Fatalf("provider read before preparation error = %v, want unavailable", err)
			}
			module := newRemoteInputLifecycleModule(t, fixture, store, fetcher)
			reservation := remoteInputLifecycleReservation(t, fixture, jobID)
			if failFirst {
				if err := module.PrepareInputs(t.Context(), reservation); !errors.Is(err, artifactfetch.ErrHTTPStatus) {
					t.Fatalf("first PrepareInputs() error = %v, want temporary HTTP failure", err)
				}
				assertInputPreparationJobState(t, fixture, jobID, job.StatusPreparingInputs, 1, 0)
				fixture.clock.Advance(time.Second)
			}
			if err := module.PrepareInputs(t.Context(), reservation); err != nil {
				t.Fatalf("PrepareInputs() error = %v", err)
			}
			assertInputPreparationJobState(t, fixture, jobID, job.StatusQueued, 2, 1)
			var objectKey, status string
			var attempts int
			var hasError bool
			if err := fixture.pool.QueryRow(t.Context(), `
SELECT artifact.object_key, preparation.status, preparation.attempt_count,
       preparation.last_error_code IS NOT NULL OR preparation.last_error_message IS NOT NULL
FROM input_artifact_preparations AS preparation
JOIN artifacts AS artifact ON artifact.tenant_id = preparation.tenant_id AND artifact.id = preparation.artifact_id
WHERE preparation.tenant_id = $1 AND preparation.job_id = $2 AND preparation.artifact_id = $3`,
				fixture.tenantID, jobID, artifactID).Scan(&objectKey, &status, &attempts, &hasError); err != nil {
				t.Fatal(err)
			}
			wantAttempts := 1
			if failFirst {
				wantAttempts++
			}
			if status != "COMPLETED" || attempts != wantAttempts || hasError {
				t.Fatalf("preparation status=%s attempts=%d has_error=%v", status, attempts, hasError)
			}
			stagingKey := fmt.Sprintf("tenants/%s/input-preparation-staging/%s/%s", fixture.tenantID, jobID, artifactID)
			if objectKey == stagingKey {
				t.Fatal("published destination is also the disposable staging key")
			}
			if _, err := store.Open(t.Context(), stagingKey); !errors.Is(err, artifact.ErrObjectNotFound) && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("completed staging read error = %v, want not found", err)
			}
			input, err := resolver.Open(t.Context(), snapshot, reference)
			if err != nil {
				t.Fatalf("provider read after preparation: %v", err)
			}
			got, readErr := io.ReadAll(input.Reader)
			closeErr := input.Reader.Close()
			if readErr != nil || closeErr != nil || !bytes.Equal(got, content) || input.MediaType != "image/png" {
				t.Fatalf("provider input differs: read=%v close=%v media=%q bytes=%d", readErr, closeErr, input.MediaType, len(got))
			}
			if err := module.PrepareInputs(t.Context(), reservation); err != nil {
				t.Fatalf("completed PrepareInputs() replay: %v", err)
			}
			if got := fetchCalls.Load(); got != int32(wantAttempts) {
				t.Fatalf("HTTP downloads = %d, want %d", got, wantAttempts)
			}
		})
	}
}

func TestPostgresRemoteInputLifecycleRejectsInvalidImageBeforeExecution(t *testing.T) {
	fixture := newIntegrationFixture(t)
	fetcher, sourceURL, fetchCalls := newRemoteInputLifecycleFetcher(t, []byte("not image bytes"), 0)
	command := inputPreparationIntegrationCommand("input-lifecycle-invalid-0001", 1)
	command.InputPreparations[0].SourceURL = sourceURL
	created, err := fixture.module.CreateJob(t.Context(), fixture.client, command)
	if err != nil {
		t.Fatal(err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	store, err := localstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	module := newRemoteInputLifecycleModule(t, fixture, store, fetcher)
	reservation := remoteInputLifecycleReservation(t, fixture, jobID)
	if err := module.PrepareInputs(t.Context(), reservation); err != nil {
		t.Fatalf("invalid image was not durably acknowledged: %v", err)
	}
	assertInputPreparationJobState(t, fixture, jobID, job.StatusFailed, 2, 0)
	assertRemoteInputLifecycleTerminal(t, fixture, jobID, artifact.ContentFailed, "invalid_image", 1)
	if err := module.PrepareInputs(t.Context(), reservation); err != nil {
		t.Fatalf("terminal PrepareInputs() replay: %v", err)
	}
	var attempts int
	if err := fixture.pool.QueryRow(t.Context(), `SELECT count(*) FROM attempts WHERE tenant_id=$1 AND job_id=$2`, fixture.tenantID, jobID).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 || fetchCalls.Load() != 1 {
		t.Fatalf("invalid input provider attempts=%d downloads=%d, want 0/1", attempts, fetchCalls.Load())
	}
}

func TestPostgresRemoteInputLifecycleExhaustedRetriesTerminateJob(t *testing.T) {
	fixture := newIntegrationFixture(t)
	fetcher, sourceURL, fetchCalls := newRemoteInputLifecycleFetcher(t, ingressPNG(t, 3, 2), 2)
	command := inputPreparationIntegrationCommand("input-lifecycle-budget-0001", 1)
	command.InputPreparations[0].SourceURL = sourceURL
	created, err := fixture.module.CreateJob(t.Context(), fixture.client, command)
	if err != nil {
		t.Fatal(err)
	}
	jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
	store, err := localstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	module := newRemoteInputLifecycleModule(t, fixture, store, fetcher, inputprep.Config{
		StoreName: "local", MaxObjectBytes: 1 << 20, MaxAttempts: 2,
	})
	reservation := remoteInputLifecycleReservation(t, fixture, jobID)
	if err := module.PrepareInputs(t.Context(), reservation); !errors.Is(err, artifactfetch.ErrHTTPStatus) {
		t.Fatalf("first PrepareInputs() error = %v, want retryable HTTP failure", err)
	}
	assertInputPreparationJobState(t, fixture, jobID, job.StatusPreparingInputs, 1, 0)
	fixture.clock.Advance(time.Second)
	if err := module.PrepareInputs(t.Context(), reservation); err != nil {
		t.Fatalf("exhausted retries were not durably acknowledged: %v", err)
	}
	assertInputPreparationJobState(t, fixture, jobID, job.StatusFailed, 2, 0)
	assertRemoteInputLifecycleTerminal(t, fixture, jobID, artifact.ContentFailed, "input_preparation_attempts_exhausted", 2)
	if err := module.PrepareInputs(t.Context(), reservation); err != nil {
		t.Fatalf("terminal PrepareInputs() replay: %v", err)
	}
	if got := fetchCalls.Load(); got != 2 {
		t.Fatalf("exhausted preparation downloads = %d, want 2", got)
	}
}

func TestPostgresRemoteInputLifecycleAvailablePreparationExpiresBeforeCompletion(t *testing.T) {
	for _, artifactExpiry := range []bool{false, true} {
		t.Run(map[bool]string{false: "preparation_deadline", true: "artifact_expiry"}[artifactExpiry], func(t *testing.T) {
			fixture := newIntegrationFixture(t)
			fetcher, sourceURL, fetchCalls := newRemoteInputLifecycleFetcher(t, ingressPNG(t, 3, 2), 0)
			command := inputPreparationIntegrationCommand("input-lifecycle-available-expiry-0001", 1)
			command.InputPreparations[0].SourceURL = sourceURL
			created, err := fixture.module.CreateJob(t.Context(), fixture.client, command)
			if err != nil {
				t.Fatal(err)
			}
			jobID := mustDatabaseID(t, created.Job.ID, idPrefixJob)
			repository := newInputPreparationIntegrationRepository(t, fixture)
			preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "crashed-worker", fixture.clock.Now())
			// Simulate a crash after durable AVAILABLE evidence, before Complete
			// commits the preparation and queues provider execution.
			preparation = makeInputPreparationAvailable(t, repository, preparation, fixture.clock.Now())
			config := inputprep.Config{StoreName: "local", MaxObjectBytes: 1 << 20, MaxElapsed: 2 * time.Minute}
			wantCode := "input_preparation_deadline_exceeded"
			wait := 3 * time.Minute
			if artifactExpiry {
				wait = preparation.ArtifactExpiresAt.Sub(fixture.clock.Now())
				config.MaxElapsed = wait + time.Hour
				wantCode = "input_artifact_expired"
			}
			fixture.clock.Advance(wait)
			store, err := localstore.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			module := newRemoteInputLifecycleModule(t, fixture, store, fetcher, config)
			reservation := remoteInputLifecycleReservation(t, fixture, jobID)
			if err := module.PrepareInputs(t.Context(), reservation); err != nil {
				t.Fatalf("expired AVAILABLE preparation was not durably acknowledged: %v", err)
			}
			assertInputPreparationJobState(t, fixture, jobID, job.StatusFailed, 2, 0)
			assertRemoteInputLifecycleTerminal(t, fixture, jobID, artifact.ContentAvailable, wantCode, 2)
			if err := module.PrepareInputs(t.Context(), reservation); err != nil {
				t.Fatalf("expired preparation replay: %v", err)
			}
			if got := fetchCalls.Load(); got != 0 {
				t.Fatalf("expired AVAILABLE preparation downloaded %d times, want 0", got)
			}
		})
	}
}

func TestPostgresRemoteInputLifecycleClaimRetainsScheduledWork(t *testing.T) {
	t.Run("retry_wait_until_exact_due_time", func(t *testing.T) {
		fixture, repository, jobID := newRemoteInputClaimFixture(t, 1)
		now := fixture.clock.Now()
		preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "first-worker", now)
		nextAttemptAt := now.Add(37*time.Second + 123*time.Millisecond)
		if err := repository.MarkRetry(t.Context(), inputprep.RetryRequest{
			Preparation: preparation, EventID: ulid.Make().String(), Code: "input_fetch_unavailable",
			Message: "temporary download failure", NextAttemptAt: nextAttemptAt, Now: now.Add(time.Millisecond),
		}); err != nil {
			t.Fatal(err)
		}
		for _, claimAt := range []time.Time{now.Add(2 * time.Millisecond), nextAttemptAt.Add(-time.Microsecond)} {
			assertRemoteInputDeferredClaim(t, repository, fixture, jobID, claimAt, nextAttemptAt)
		}
		reclaimed := claimInputPreparation(t, repository, fixture.tenantID, jobID, "next-worker", nextAttemptAt)
		if reclaimed.ArtifactID != preparation.ArtifactID || reclaimed.AttemptCount != 2 || reclaimed.LastErrorCode != "" || reclaimed.LastErrorMessage != "" {
			t.Fatalf("due preparation was not reclaimed cleanly: %+v", reclaimed)
		}
		assertInputPreparationJobState(t, fixture, jobID, job.StatusPreparingInputs, 1, 0)
	})

	t.Run("active_worker_lease_until_expiry", func(t *testing.T) {
		fixture, repository, jobID := newRemoteInputClaimFixture(t, 1)
		now := fixture.clock.Now()
		preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "active-worker", now)
		for _, claimAt := range []time.Time{now.Add(time.Millisecond), preparation.LeaseExpiresAt.Add(-time.Microsecond)} {
			assertRemoteInputDeferredClaim(t, repository, fixture, jobID, claimAt, preparation.LeaseExpiresAt)
		}
		var owner string
		var attempts int
		var version uint64
		if err := fixture.pool.QueryRow(t.Context(), `SELECT lease_owner, attempt_count, version
FROM input_artifact_preparations WHERE tenant_id=$1 AND job_id=$2`, fixture.tenantID, jobID).Scan(&owner, &attempts, &version); err != nil {
			t.Fatal(err)
		}
		if owner != preparation.LeaseOwner || attempts != preparation.AttemptCount || version != preparation.Version {
			t.Fatalf("early claim changed active lease: owner=%s attempts=%d version=%d", owner, attempts, version)
		}
		reclaimed := claimInputPreparation(t, repository, fixture.tenantID, jobID, "recovery-worker", preparation.LeaseExpiresAt)
		if reclaimed.ArtifactID != preparation.ArtifactID || reclaimed.LeaseOwner != "recovery-worker" || reclaimed.AttemptCount != 2 {
			t.Fatalf("expired lease was not reclaimed: %+v", reclaimed)
		}
	})

	t.Run("terminal_job_ignores_future_preparation", func(t *testing.T) {
		fixture, repository, jobID := newRemoteInputClaimFixture(t, 2)
		now := fixture.clock.Now()
		failed := claimInputPreparation(t, repository, fixture.tenantID, jobID, "failing-worker", now)
		waiting := claimInputPreparation(t, repository, fixture.tenantID, jobID, "waiting-worker", now)
		if err := repository.MarkRetry(t.Context(), inputprep.RetryRequest{
			Preparation: waiting, EventID: ulid.Make().String(), Code: "input_fetch_unavailable",
			Message: "temporary download failure", NextAttemptAt: now.Add(time.Minute), Now: now.Add(time.Millisecond),
		}); err != nil {
			t.Fatal(err)
		}
		if err := repository.MarkFailed(t.Context(), inputprep.FailureRequest{
			Preparation: failed, EventID: ulid.Make().String(), Code: "invalid_image",
			Message: "invalid source image", Now: now.Add(2 * time.Millisecond),
		}); err != nil {
			t.Fatal(err)
		}
		assertRemoteInputIdleClaim(t, repository, fixture, jobID, now.Add(3*time.Millisecond))
		// A stale preparation can also be due after the Job is terminal.
		// Claim must roll back its provisional lease in that case.
		assertRemoteInputIdleClaim(t, repository, fixture, jobID, now.Add(time.Minute))
		var status string
		var attempts int
		if err := fixture.pool.QueryRow(t.Context(), `SELECT status, attempt_count
FROM input_artifact_preparations WHERE tenant_id=$1 AND job_id=$2 AND artifact_id=$3`,
			fixture.tenantID, jobID, waiting.ArtifactID).Scan(&status, &attempts); err != nil {
			t.Fatal(err)
		}
		if status != "RETRY_WAIT" || attempts != 1 {
			t.Fatalf("terminal Job stale preparation changed: status=%s attempts=%d", status, attempts)
		}
		assertInputPreparationJobState(t, fixture, jobID, job.StatusFailed, 2, 0)
	})

	t.Run("queued_job_after_completion_is_idle", func(t *testing.T) {
		fixture, repository, jobID := newRemoteInputClaimFixture(t, 1)
		now := fixture.clock.Now()
		preparation := claimInputPreparation(t, repository, fixture.tenantID, jobID, "completing-worker", now)
		preparation = makeInputPreparationAvailable(t, repository, preparation, now)
		if _, err := repository.Complete(t.Context(), inputprep.CompletionRequest{
			Preparation: preparation, EventID: ulid.Make().String(), OutboxID: ulid.Make().String(), Now: now.Add(3 * time.Millisecond),
		}); err != nil {
			t.Fatal(err)
		}
		assertRemoteInputIdleClaim(t, repository, fixture, jobID, now.Add(4*time.Millisecond))
		assertInputPreparationJobState(t, fixture, jobID, job.StatusQueued, 2, 1)
	})
}

func newRemoteInputClaimFixture(t *testing.T, inputCount int) (integrationFixture, *InputPreparationRepository, string) {
	t.Helper()
	fixture := newIntegrationFixture(t)
	created, err := fixture.module.CreateJob(t.Context(), fixture.client, inputPreparationIntegrationCommand("input-lifecycle-claim-0001", inputCount))
	if err != nil {
		t.Fatal(err)
	}
	return fixture, newInputPreparationIntegrationRepository(t, fixture), mustDatabaseID(t, created.Job.ID, idPrefixJob)
}

func assertRemoteInputDeferredClaim(t *testing.T, repository *InputPreparationRepository, fixture integrationFixture, jobID string, now, wantRetryAt time.Time) {
	t.Helper()
	_, found, err := repository.ClaimForJob(t.Context(), inputprep.ClaimRequest{
		TenantID: fixture.tenantID, JobID: jobID, LeaseOwner: "early-worker", LeaseExpiresAt: now.Add(time.Minute), Now: now,
	})
	var delayed *inputprep.RetryError
	if found || !errors.As(err, &delayed) || !errors.Is(err, inputprep.ErrMoreWork) {
		t.Fatalf("early ClaimForJob() found=%v error=%v, want deferred remaining work", found, err)
	}
	if !delayed.RetryAt.Equal(wantRetryAt) {
		t.Fatalf("early claim retry time=%s, want %s", delayed.RetryAt, wantRetryAt)
	}
}

func assertRemoteInputIdleClaim(t *testing.T, repository *InputPreparationRepository, fixture integrationFixture, jobID string, now time.Time) {
	t.Helper()
	_, found, err := repository.ClaimForJob(t.Context(), inputprep.ClaimRequest{
		TenantID: fixture.tenantID, JobID: jobID, LeaseOwner: "obsolete-worker", LeaseExpiresAt: now.Add(time.Minute), Now: now,
	})
	if found || err != nil {
		t.Fatalf("obsolete ClaimForJob() found=%v error=%v, want idle nil", found, err)
	}
}

func assertRemoteInputLifecycleTerminal(t *testing.T, fixture integrationFixture, jobID string, wantArtifactStatus artifact.ContentStatus, wantCode string, wantAttempts int) {
	t.Helper()
	var status, artifactStatus, code, sourceURL string
	var attempts int
	var hasLease bool
	if err := fixture.pool.QueryRow(t.Context(), `
SELECT preparation.status, artifact.content_status, preparation.last_error_code, preparation.attempt_count,
       preparation.lease_owner IS NOT NULL OR preparation.lease_expires_at IS NOT NULL, preparation.source_url
FROM input_artifact_preparations AS preparation
JOIN artifacts AS artifact ON artifact.tenant_id = preparation.tenant_id AND artifact.id = preparation.artifact_id
WHERE preparation.tenant_id = $1 AND preparation.job_id = $2`, fixture.tenantID, jobID).Scan(
		&status, &artifactStatus, &code, &attempts, &hasLease, &sourceURL,
	); err != nil {
		t.Fatal(err)
	}
	if status != "FAILED" || artifactStatus != string(wantArtifactStatus) || code != wantCode || attempts != wantAttempts || hasLease {
		t.Fatalf("terminal preparation=%s artifact=%s code=%s attempts=%d leased=%v, want FAILED/%s/%s/%d/false",
			status, artifactStatus, code, attempts, hasLease, wantArtifactStatus, wantCode, wantAttempts)
	}
	if sourceURL != "https://redacted.invalid/" {
		t.Fatal("terminal preparation retained its remote source URL")
	}
}

func newRemoteInputLifecycleFetcher(t *testing.T, content []byte, failures int) (*artifactfetch.Fetcher, string, *atomic.Int32) {
	t.Helper()
	calls := &atomic.Int32{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.TLS == nil || request.TLS.NegotiatedProtocol != "http/1.1" {
			t.Errorf("remote image request negotiated %v, want HTTP/1.1", request.Proto)
		}
		if calls.Add(1) <= int32(failures) {
			http.Error(writer, "temporary image endpoint failure", http.StatusServiceUnavailable)
			return
		}
		writer.Header().Set("Content-Type", "image/png")
		_, _ = writer.Write(content)
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	server.StartTLS()
	t.Cleanup(server.Close)
	_, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig := server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsConfig.NextProtos = []string{"h2", "http/1.1"}
	fetcher, err := artifactfetch.New(artifactfetch.FetchPolicy{
		MaxBytes: 1 << 20, RequestTimeout: 3 * time.Second,
		AllowedPorts:    map[int]struct{}{port: {}},
		AllowAddress:    func(address netip.Addr) bool { return address.IsLoopback() },
		TLSClientConfig: tlsConfig, Egress: egress.NewFactory(egress.Selector{Direct: true}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return fetcher, server.URL + "/reference.png", calls
}

func newRemoteInputLifecycleModule(t *testing.T, fixture integrationFixture, store artifact.StagingStore, fetcher inputprep.Fetcher, configs ...inputprep.Config) *inputprep.Module {
	t.Helper()
	validator, err := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 1_000, MaxDimension: 100})
	if err != nil {
		t.Fatal(err)
	}
	config := inputprep.Config{StoreName: "local", MaxObjectBytes: 1 << 20}
	if len(configs) > 0 {
		config = configs[0]
	}
	module, err := inputprep.NewModule(newInputPreparationIntegrationRepository(t, fixture), store, fetcher, validator,
		idgen.NewULIDGenerator(fixture.clock), fixture.clock, config)
	if err != nil {
		t.Fatal(err)
	}
	return module
}

func remoteInputLifecycleReservation(t *testing.T, fixture integrationFixture, jobID string) scheduling.Reservation {
	t.Helper()
	var outboxID, domain string
	var version uint64
	var availableAt time.Time
	if err := fixture.pool.QueryRow(context.Background(), `SELECT id, aggregate_version, scheduling_domain_id, available_at
FROM outbox_events WHERE tenant_id=$1 AND aggregate_id=$2 AND action='PREPARE_INPUTS'`,
		fixture.tenantID, jobID).Scan(&outboxID, &version, &domain, &availableAt); err != nil {
		t.Fatal(err)
	}
	return scheduling.Reservation{
		Item: scheduling.WorkItem{SchemaVersion: scheduling.WorkItemSchemaVersion, OutboxID: outboxID,
			TenantID: fixture.tenantID, JobID: jobID, JobVersion: version, Action: scheduling.ActionPrepareInputs, AvailableAt: availableAt},
		Lease: scheduling.ActionLease{Domain: domain, OutboxID: outboxID, JobID: jobID, JobVersion: version,
			Token: "0123456789abcdefghijklmnopqrstuvwxyzABCDEFG", ExpiresAt: fixture.clock.Now().Add(time.Minute)},
		ReservedAt: fixture.clock.Now(),
	}
}
