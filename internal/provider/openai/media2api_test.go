package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func media2APISnapshot(operation media.Operation) provider.ExecutionSnapshot {
	snapshot := testSnapshot(operation)
	snapshot.Protocol = "MEDIA2API"
	snapshot.AdapterRevision = Media2APIAdapterRevision
	return snapshot
}

func media2APIExecutor(t *testing.T, config Config) *Executor {
	t.Helper()
	config.APIKey = "test-media2api-key"
	executor, err := NewMedia2API(config)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

func TestMedia2APIRequiresExplicitAddress(t *testing.T) {
	for _, address := range []string{"", " \t"} {
		if _, err := NewMedia2API(Config{BaseURL: address}); err == nil {
			t.Fatal("Media2API adapter defaulted to the official OpenAI address")
		}
	}
}

func TestMedia2APIGenerationPreservesExtendedOptionsAndSizePrecedence(t *testing.T) {
	for _, withSize := range []bool{false, true} {
		t.Run(map[bool]string{false: "ratio", true: "size"}[withSize], func(t *testing.T) {
			requests := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" || r.Header.Get("X-Media2API-Protocol") != "MEDIA2API" {
					t.Errorf("request identity = %s %s %s", r.Method, r.URL.Path, r.Header.Get("X-Media2API-Protocol"))
				}
				if r.Header.Get("Authorization") != "Bearer test-media2api-key" || r.Header.Get("Idempotency-Key") == "" {
					t.Error("missing upstream authentication or idempotency key")
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				requests <- body
				_, _ = io.WriteString(w, `{"created":1,"data":[{"url":"https://images.example/result.png"}]}`)
			}))
			defer server.Close()
			executor := media2APIExecutor(t, Config{BaseURL: server.URL + "/v1", Headers: http.Header{"X-Media2api-Protocol": {"OPENAI"}}})
			snapshot := media2APISnapshot(media.OperationGenerate)
			snapshot.Request.NegativePrompt = "no text"
			snapshot.Request.Output.AspectRatio = "3:2"
			snapshot.Request.Output.Quality = "high"
			snapshot.Request.ProviderOptions = map[string]json.RawMessage{
				"image_size": json.RawMessage(`"2K"`), "output_format": json.RawMessage(`"webp"`),
				"response_format": json.RawMessage(`"url"`),
			}
			if withSize {
				snapshot.Request.Output.Width, snapshot.Request.Output.Height = 1536, 1024
			}
			result := executor.Submit(context.Background(), snapshot)
			if err := result.Validate(); err != nil || result.Disposition != provider.SubmissionCompleted {
				t.Fatalf("submission = %+v, validation = %v", result, err)
			}
			body := <-requests
			for key, want := range map[string]any{"model": "relay-image-model", "prompt": "draw a lake", "n": float64(1), "negative_prompt": "no text", "quality": "high", "output_format": "webp", "response_format": "url"} {
				if body[key] != want {
					t.Errorf("%s = %v, want %v", key, body[key], want)
				}
			}
			if withSize {
				if body["size"] != "1536x1024" || body["aspect_ratio"] != nil || body["image_size"] != nil {
					t.Fatalf("explicit size did not take precedence: %+v", body)
				}
			} else if body["aspect_ratio"] != "3:2" || body["image_size"] != "2K" || body["size"] != nil {
				t.Fatalf("ratio and resolution lost: %+v", body)
			}
		})
	}
}

type media2APIInputResolver struct {
	readers []*trackingInputReader
	urls    int
}

func (resolver *media2APIInputResolver) Open(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (provider.Input, error) {
	reader := &trackingInputReader{Reader: strings.NewReader("image-" + ref.ArtifactID)}
	resolver.readers = append(resolver.readers, reader)
	return provider.Input{Reader: reader, MediaType: "image/png"}, nil
}

func (resolver *media2APIInputResolver) URL(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (string, error) {
	resolver.urls++
	return "https://inputs.example/" + ref.ArtifactID, nil
}

func TestMedia2APIReferenceTransportAndMask(t *testing.T) {
	for _, test := range []struct {
		name       string
		conversion bool
		target     string
	}{
		{"preserve mixed transports", false, ""},
		{"disabled ignores saved target", false, "BASE64"},
		{"URL to Base64", true, "BASE64"},
		{"Base64 to URL", true, "URL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/images/edits" || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("edit envelope = %s %s", r.URL.Path, r.Header.Get("Content-Type"))
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				requests <- body
				_, _ = io.WriteString(w, `{"data":[{"url":"https://images.example/result.png"}]}`)
			}))
			defer server.Close()
			resolver := &media2APIInputResolver{}
			executor := media2APIExecutor(t, Config{BaseURL: server.URL + "/v1", InputResolver: resolver})
			snapshot := media2APISnapshot(media.OperationEdit)
			snapshot.Request.Inputs = []media.ArtifactReference{
				{ArtifactID: "reference-url", MediaType: "image/png", SourceFormat: "URL"},
				{ArtifactID: "reference-base64", MediaType: "image/png", SourceFormat: "BASE64"},
			}
			snapshot.Request.Mask = &media.ArtifactReference{ArtifactID: "mask", MediaType: "image/png", SourceFormat: "BASE64"}
			snapshot.ProcessingPolicy.Media = channelpolicy.Media{ReferenceConversion: &test.conversion, ReferenceFormat: test.target}
			result := executor.Submit(context.Background(), snapshot)
			if err := result.Validate(); err != nil || result.Disposition != provider.SubmissionCompleted {
				t.Fatalf("edit = %+v, validation = %v", result, err)
			}
			body := <-requests
			images, ok := body["images"].([]any)
			if !ok || len(images) != 2 {
				t.Fatalf("references = %+v", body)
			}
			values := []string{images[0].(map[string]any)["image_url"].(string), images[1].(map[string]any)["image_url"].(string), body["mask"].(map[string]any)["image_url"].(string)}
			wantReads, wantURLs := 0, 0
			for index, ref := range append(snapshot.Request.Inputs, *snapshot.Request.Mask) {
				format := ref.SourceFormat
				if test.conversion {
					format = test.target
				}
				want := "https://inputs.example/" + ref.ArtifactID
				if format == "BASE64" {
					want = "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("image-"+ref.ArtifactID))
					wantReads++
				} else {
					wantURLs++
				}
				if values[index] != want {
					t.Errorf("reference %d = %s, want %s", index, values[index], want)
				}
			}
			if len(resolver.readers) != wantReads || resolver.urls != wantURLs {
				t.Fatalf("resolver calls: reads=%d URLs=%d, want %d/%d", len(resolver.readers), resolver.urls, wantReads, wantURLs)
			}
			for _, reader := range resolver.readers {
				if !reader.closed.Load() {
					t.Fatal("reference input stream leaked")
				}
			}
		})
	}
}

func TestMedia2APIFrozenIdentityBlocksEveryHTTPAction(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	executor := media2APIExecutor(t, Config{BaseURL: server.URL + "/v1"})
	for name, mutate := range map[string]func(*provider.ExecutionSnapshot){
		"protocol": func(s *provider.ExecutionSnapshot) { s.Protocol = "OPENAI" },
		"revision": func(s *provider.ExecutionSnapshot) { s.AdapterRevision = AdapterRevision },
		"template": func(s *provider.ExecutionSnapshot) { s.TemplateRevision = "unexpected-template" },
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := media2APISnapshot(media.OperationGenerate)
			mutate(&snapshot)
			operation := provider.OperationContext{Execution: snapshot, Remote: provider.RemoteOperation{ID: "job-upstream"}}
			submit := executor.Submit(context.Background(), snapshot)
			if err := submit.Validate(); err != nil || submit.Disposition != provider.SubmissionNotSent {
				t.Fatalf("submit = %+v, validation = %v", submit, err)
			}
			poll := executor.Poll(context.Background(), operation)
			if err := poll.Validate(); err != nil || poll.Disposition != provider.PollAmbiguous {
				t.Fatalf("poll = %+v, validation = %v", poll, err)
			}
			cancel := executor.Cancel(context.Background(), operation)
			if err := cancel.Validate(); err != nil || cancel.Disposition != provider.CancellationNotSent {
				t.Fatalf("cancel = %+v, validation = %v", cancel, err)
			}
			reconcile := executor.Reconcile(context.Background(), provider.ReconciliationRequest{Execution: snapshot, Remote: &operation.Remote})
			if err := reconcile.Validate(); err != nil || reconcile.Disposition != provider.ReconciliationReviewRequired {
				t.Fatalf("reconcile = %+v, validation = %v", reconcile, err)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatal("mismatched frozen adapter identity reached upstream")
	}
}

func TestMedia2APIAsyncLifecycleDoesNotResubmitDuringRecovery(t *testing.T) {
	var submissions, polls, cancellations atomic.Int64
	var canceled atomic.Bool
	snapshot := media2APISnapshot(media.OperationGenerate)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Media2API-Protocol") != "MEDIA2API" {
			t.Error("lifecycle request lost its protocol selector")
		}
		if r.Header.Get("Authorization") != "Bearer test-media2api-key" || r.Header.Get("Idempotency-Key") != snapshot.ProviderIdempotencyKey {
			t.Error("lifecycle request changed its frozen authentication or idempotency key")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/images/generations":
			submissions.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"id":"job-upstream","status":"pending"}`)
		case "GET /v1/images/jobs/job-upstream":
			polls.Add(1)
			if canceled.Load() {
				_, _ = io.WriteString(w, `{"id":"job-upstream","status":"canceled"}`)
			} else {
				w.Header().Set("Retry-After", "3")
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"id":"job-upstream","status":"pending"}`)
			}
		case "POST /v1/images/jobs/job-upstream/cancel":
			cancellations.Add(1)
			canceled.Store(true)
			_, _ = io.WriteString(w, `{"id":"job-upstream","status":"canceled"}`)
		default:
			t.Errorf("unexpected upstream action %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	executor := media2APIExecutor(t, Config{BaseURL: server.URL + "/v1"})
	submission := executor.Submit(context.Background(), snapshot)
	if err := submission.Validate(); err != nil || submission.Disposition != provider.SubmissionAccepted || submission.Remote.ID != "job-upstream" {
		t.Fatalf("submission = %+v, validation = %v", submission, err)
	}
	operation := provider.OperationContext{Execution: snapshot, Remote: *submission.Remote}
	poll := executor.Poll(context.Background(), operation)
	if err := poll.Validate(); err != nil || poll.Disposition != provider.PollPending || poll.RetryAfter != 3*time.Second {
		t.Fatalf("poll = %+v, validation = %v", poll, err)
	}
	recovery := provider.ReconciliationRequest{Execution: snapshot, Remote: submission.Remote}
	reconcile := executor.Reconcile(context.Background(), recovery)
	if err := reconcile.Validate(); err != nil || reconcile.Disposition != provider.ReconciliationPending {
		t.Fatalf("reconcile = %+v, validation = %v", reconcile, err)
	}
	missing := executor.Reconcile(context.Background(), provider.ReconciliationRequest{Execution: snapshot})
	if err := missing.Validate(); err != nil || missing.Disposition != provider.ReconciliationReviewRequired {
		t.Fatalf("missing evidence = %+v, validation = %v", missing, err)
	}
	cancel := executor.Cancel(context.Background(), operation)
	if err := cancel.Validate(); err != nil || cancel.Disposition != provider.CancellationConfirmed {
		t.Fatalf("cancel = %+v, validation = %v", cancel, err)
	}
	poll = executor.Poll(context.Background(), operation)
	if err := poll.Validate(); err != nil || poll.Disposition != provider.PollFailed || poll.Failure.Class != provider.FailureCanceled {
		t.Fatalf("canceled poll = %+v, validation = %v", poll, err)
	}
	reconcile = executor.Reconcile(context.Background(), recovery)
	if err := reconcile.Validate(); err != nil || reconcile.Disposition != provider.ReconciliationCanceled {
		t.Fatalf("canceled recovery = %+v, validation = %v", reconcile, err)
	}
	if submissions.Load() != 1 || polls.Load() != 4 || cancellations.Load() != 1 {
		t.Fatalf("HTTP actions: submits=%d polls=%d cancels=%d", submissions.Load(), polls.Load(), cancellations.Load())
	}
}

func TestMedia2APICancellationRequiresTerminalEvidence(t *testing.T) {
	for _, test := range []struct {
		body string
		want provider.CancellationDisposition
	}{
		{`{"status":"canceled"}`, provider.CancellationConfirmed},
		{`{"status":"cancelled"}`, provider.CancellationConfirmed},
		{`{"status":"pending"}`, provider.CancellationRequested},
		{`{"status":"running"}`, provider.CancellationRequested},
		{`{"status":"succeeded"}`, provider.CancellationTooLate},
		{`{"status":"failed"}`, provider.CancellationTooLate},
		{`{"data":[{"url":"https://images.example/result.png"}]}`, provider.CancellationTooLate},
		{`{"error":{"message":"completed"}}`, provider.CancellationTooLate},
		{`{"status":"unknown"}`, provider.CancellationAmbiguous},
		{`{}`, provider.CancellationAmbiguous},
		{`not JSON`, provider.CancellationAmbiguous},
	} {
		t.Run(test.body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, test.body) }))
			defer server.Close()
			executor := media2APIExecutor(t, Config{BaseURL: server.URL + "/v1"})
			result := executor.Cancel(context.Background(), provider.OperationContext{Execution: media2APISnapshot(media.OperationGenerate), Remote: provider.RemoteOperation{ID: "job-upstream"}})
			if err := result.Validate(); err != nil || result.Disposition != test.want {
				t.Fatalf("cancel = %+v, want %s, validation = %v", result, test.want, err)
			}
		})
	}
}
