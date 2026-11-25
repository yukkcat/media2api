package nativebridge_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/intake/memory"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	unifiedasyncin "github.com/yukkcat/media2api/internal/protocol/inbound/unifiedasync"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestNativeTimeoutDoesNotReplayClientSubmission(t *testing.T) {
	for _, test := range []struct {
		name, path, body, outputField string
	}{
		{"openai", "/v1/images/generations", `{"model":"image-pro","prompt":"one image","response_format":"b64_json"}`, "data"},
		{"gemini", "/v1beta/models/image-pro:generateContent", `{"contents":[{"parts":[{"text":"one image"}]}],"generationConfig":{"responseModalities":["IMAGE"]}}`, "candidates"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, state, repository, _ := newRecoveryHTTPFixture(t)
			request := func(method, path, body string) *http.Response {
				t.Helper()
				req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer recovery-client")
				req.Header.Set("x-goog-api-key", "recovery-client")
				req.Header.Set("Idempotency-Key", "native-recovery-1")
				response, err := server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = response.Body.Close() })
				return response
			}

			first := request(http.MethodPost, test.path, test.body)
			defer func() { _ = first.Body.Close() }()
			if first.StatusCode != http.StatusGatewayTimeout {
				t.Fatalf("native create status = %d, want 504", first.StatusCode)
			}
			jobID := first.Header.Get("X-Media2API-Job-ID")
			if jobID == "" || first.Header.Get("Retry-After") == "" {
				t.Fatalf("missing recovery identity or backoff: %v", first.Header)
			}
			// Native timeout responses identify the durable Job for diagnostics only.
			if location := first.Header.Get("Location"); location != "" {
				followed := request(http.MethodGet, location, "")
				defer func() { _ = followed.Body.Close() }()
				t.Errorf("native timeout advertises an unusable Location %q (GET status %d); recovery requires the original native request", location, followed.StatusCode)
			}
			for _, endpoint := range []struct{ method, suffix string }{
				{http.MethodGet, ""}, {http.MethodGet, "/artifacts"}, {http.MethodPost, "/cancel"},
			} {
				response := request(endpoint.method, "/v1/jobs/"+jobID+endpoint.suffix, "")
				_ = response.Body.Close()
				if response.StatusCode != http.StatusNotFound {
					t.Errorf("cross-protocol %s %s = %d, want 404", endpoint.method, endpoint.suffix, response.StatusCode)
				}
			}

			state.complete()
			replayed := request(http.MethodPost, test.path, test.body)
			defer func() { _ = replayed.Body.Close() }()
			if replayed.StatusCode != http.StatusGatewayTimeout || replayed.Header.Get("Idempotency-Replayed") != "" || replayed.Header.Get("X-Media2API-Job-ID") == "" || replayed.Header.Get("X-Media2API-Job-ID") == jobID {
				t.Fatalf("repeated native request was replayed: status = %d, headers = %v", replayed.StatusCode, replayed.Header)
			}
			stats := repository.Stats()

			if stats.Jobs != 2 || stats.Outbox != 2 {
				t.Fatalf("repeated native request did not create a new acceptance fact: stats=%+v", stats)
			}
		})
	}
}

func newRecoveryHTTPFixture(t *testing.T) (*httptest.Server, *recoveryState, *memory.Adapter, intake.AuthenticatedClient) {
	t.Helper()
	client := intake.AuthenticatedClient{
		TenantID: "ten_recovery", ClientKeyID: "ck_recovery",
	}
	revision := intake.ModelRevision{
		ID: "mr_recovery", TenantID: client.TenantID, PublicModelID: "image-pro", SchedulingDomainID: "m2a:{img:000}",
		Capabilities: intake.Capabilities{MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate}, MaxOutputs: 1}, PartialOutputPolicy: "REQUIRE_ALL",
	}
	repository, err := memory.NewAdapter(memory.Config{

		ModelRevisions: []intake.ModelRevision{revision},
		Grants:         []memory.Grant{{TenantID: client.TenantID, ClientKeyID: client.ClientKeyID, PublicModelID: revision.PublicModelID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	manualClock := testkit.NewManualClock(time.Date(2026, 9, 5, 10, 0, 0, 0, time.UTC))
	creator, err := intake.NewModule(repository, idgen.NewULIDGenerator(manualClock), manualClock)
	if err != nil {
		t.Fatal(err)
	}
	state := &recoveryState{creator: creator}
	waiter, err := nativebridge.New(state, nativebridge.Config{
		MaxConcurrentWaiters: 1, Timeout: 8 * time.Millisecond,
		MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	authenticator := clienthttp.AuthenticatorFunc(func(_ context.Context, token string) (intake.AuthenticatedClient, error) {
		if token != "recovery-client" {
			return intake.AuthenticatedClient{}, clienthttp.ErrInvalidClientKey
		}
		return client, nil
	})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	openAIHandler, err := openaiin.NewHandler(state, state, waiter, authenticator, logger)
	if err != nil {
		t.Fatal(err)
	}
	geminiHandler, err := geminiin.NewHandler(state, state, waiter, authenticator, logger)
	if err != nil {
		t.Fatal(err)
	}
	unifiedHandler, err := unifiedasyncin.NewHandler(state, state, authenticator, logger)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/images/generations", openAIHandler)
	mux.Handle("/v1beta/models/", geminiHandler)
	mux.Handle("/", unifiedHandler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, state, repository, client
}

// The HTTP fixture uses the real Intake admission implementation and
// a controller enforcing the same ownership tuple as the PostgreSQL lookup.
type recoveryState struct {
	mu      sync.Mutex
	creator intake.Creator
	job     jobcontrol.Job
}

func (state *recoveryState) CreateJob(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	result, err := state.creator.CreateJob(ctx, client, command)
	if err == nil {
		state.mu.Lock()
		state.job = jobcontrol.Job{Snapshot: result.Job}
		state.mu.Unlock()
	}
	return result, err
}

func (state *recoveryState) GetJob(_ context.Context, client intake.AuthenticatedClient, identity intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.job.Snapshot.ID != jobID || state.job.Snapshot.TenantID != client.TenantID || state.job.Snapshot.ClientKeyID != client.ClientKeyID || state.job.Snapshot.ClientProtocol != identity {
		return jobcontrol.Job{}, jobcontrol.ErrNotFound
	}
	return state.job, nil
}

func (state *recoveryState) ListArtifacts(ctx context.Context, client intake.AuthenticatedClient, identity intake.ClientProtocolIdentity, jobID string, _ jobcontrol.Projection) (jobcontrol.ArtifactProjectionResult, error) {
	if _, err := state.GetJob(ctx, client, identity, jobID); err != nil {
		return jobcontrol.ArtifactProjectionResult{}, err
	}
	return jobcontrol.NewArtifactProjectionResult([]jobcontrol.Artifact{{ID: "art_recovery", Bytes: []byte("verified image"), MediaType: "image/png"}}, nil), nil
}

func (state *recoveryState) CancelJob(ctx context.Context, client intake.AuthenticatedClient, identity intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	return state.GetJob(ctx, client, identity, jobID)
}

func (state *recoveryState) complete() {
	state.mu.Lock()
	defer state.mu.Unlock()
	state.job.Snapshot.Status = job.StatusSucceeded
	state.job.Snapshot.CompletedAt = state.job.Snapshot.CreatedAt.Add(time.Second)
	state.job.Result = &media.Result{}
}
