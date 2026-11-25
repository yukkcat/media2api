package jobcontrol

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	artifactstore "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestTransientCollectionErrorDoesNotBlockManagedFallback(t *testing.T) {
	payload := []byte("verified managed fallback")
	managed := validArtifact(payload)
	external := Artifact{External: true, ID: "art_01J6FH8K9M7N2Q4R6S8T0V1W3X", MediaType: "image/png"}
	for _, tc := range []struct {
		name      string
		artifacts []Artifact
		wantError bool
	}{
		{name: "all outputs fell back to managed", artifacts: []Artifact{managed}},
		{name: "managed and missing direct output", artifacts: []Artifact{managed, external}, wantError: true},
		{name: "missing direct output", artifacts: []Artifact{external}, wantError: true},
	} {
		for _, projection := range []Projection{ProjectionURL, ProjectionBase64} {
			t.Run(tc.name+"/"+string(projection), func(t *testing.T) {
				repository := &recordingRepository{artifacts: tc.artifacts}
				objects := &recordingObjects{values: map[string][]byte{managed.ObjectKey: payload}}
				module := newTestModule(t, repository, objects)
				module.config.URLSigner = &recordingURLSigner{projection: artifactstore.SignedURL{
					URL: "https://stored.example/fallback.png", ExpiresAt: fixedClock{}.Now().Add(time.Minute),
				}}
				ctx := WithTransientOutputError(context.Background(), ErrProjectionTooLarge)
				result, err := module.ListArtifacts(ctx, testClient(), testClientProtocol(), testJobID, projection)
				defer result.Release()
				if tc.wantError {
					if !errors.Is(err, ErrProjectionTooLarge) || objects.opens != 0 {
						t.Fatalf("lost direct output must retain collection error: err=%v reads=%d", err, objects.opens)
					}
					return
				}
				if err != nil || len(result.Artifacts) != 1 {
					t.Fatalf("managed fallback projection failed: %v", err)
				}
				if projection == ProjectionURL && result.Artifacts[0].URL != "https://stored.example/fallback.png" {
					t.Fatal("managed fallback URL unavailable")
				}
				if projection == ProjectionBase64 && string(result.Artifacts[0].Bytes) != string(payload) {
					t.Fatal("managed fallback bytes unavailable")
				}
			})
		}
	}
}

func TestTransientOutputURLProjection(t *testing.T) {
	const id = "01J6FH8K9M7N2Q4R6S8T0V1W3X"
	link := "https://cdn.example.test/image.png?token=secret"
	client := testClient()
	event := provider.TransientOutputEvent{TenantID: client.TenantID, JobID: testJobID, Output: provider.TransientOutputDescriptor{ID: id, MediaType: "image/png", URL: link}}
	repository := &recordingRepository{artifacts: []Artifact{{External: true, ID: "art_" + id, MediaType: "image/png"}}}
	objects := &recordingObjects{}
	module := newTestModule(t, repository, objects)
	project := func(events []provider.TransientOutputEvent) (ArtifactProjectionResult, error) {
		return module.ListArtifacts(WithTransientOutputs(context.Background(), events), client, testClientProtocol(), testJobID, ProjectionURL)
	}
	result, err := project([]provider.TransientOutputEvent{event})
	if err != nil || len(result.Artifacts) != 1 || result.Artifacts[0].URL != link || objects.opens != 0 {
		t.Fatalf("live output projection failed: %v, reads %d", err, objects.opens)
	}
	for name, change := range map[string]func(*provider.TransientOutputEvent){
		"other tenant":     func(e *provider.TransientOutputEvent) { e.TenantID = "other" },
		"other job":        func(e *provider.TransientOutputEvent) { e.JobID = "other" },
		"other artifact":   func(e *provider.TransientOutputEvent) { e.Output.ID = "01J6FH8K9M7N2Q4R6S8T0V1W3Y" },
		"other media type": func(e *provider.TransientOutputEvent) { e.Output.MediaType = "image/jpeg" },
		"invalid URL":      func(e *provider.TransientOutputEvent) { e.Output.URL = "javascript:bad" },
	} {
		t.Run(name, func(t *testing.T) {
			bad := event
			change(&bad)
			if _, err := project([]provider.TransientOutputEvent{bad}); !errors.Is(err, ErrURLProjectionUnavailable) {
				t.Fatalf("unmatched event returned result: %v", err)
			}
		})
	}
	conflicting := event
	conflicting.Output.URL = "https://cdn.example.test/other.png"
	if _, err := project([]provider.TransientOutputEvent{event, conflicting}); !errors.Is(err, ErrURLProjectionUnavailable) {
		t.Fatalf("conflicting events returned result: %v", err)
	}
	if repository.artifacts[0].URL != "" {
		t.Fatal("transient URL was written back into the repository")
	}
}

func TestTransientBase64ProjectionIsRequestLocalAndBudgeted(t *testing.T) {
	const id = "01J6FH8K9M7N2Q4R6S8T0V1W3X"
	client := testClient()
	payload := []byte("verified image bytes")
	event := provider.TransientOutputEvent{TenantID: client.TenantID, JobID: testJobID, Output: provider.TransientOutputDescriptor{ID: id, MediaType: "image/png", Base64: base64.StdEncoding.EncodeToString(payload)}}
	repository := &recordingRepository{artifacts: []Artifact{{External: true, ID: "art_" + id, MediaType: "image/png"}}}
	objects := &recordingObjects{}
	module := newTestModule(t, repository, objects)
	ctx := WithTransientOutputs(context.Background(), []provider.TransientOutputEvent{event})
	result, err := module.ListArtifacts(ctx, client, testClientProtocol(), testJobID, ProjectionBase64)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Artifacts[0].Bytes) != string(payload) || objects.opens != 0 || repository.artifacts[0].Bytes != nil || repository.artifacts[0].transientBase64 != "" {
		t.Fatal("direct bytes were lost or persisted")
	}
	result.Release()
	if _, err := module.ListArtifacts(context.Background(), client, testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) {
		t.Fatalf("missing live output = %v", err)
	}
	module.config.MaxBase64ArtifactBytes = int64(len(payload) - 1)
	if _, err := module.ListArtifacts(ctx, client, testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionTooLarge) {
		t.Fatalf("byte limit error = %v", err)
	}
	module.config.MaxBase64ArtifactBytes = int64(len(payload))
	if !module.base64.TryAcquire(module.config.MaxBase64InFlightBytes) {
		t.Fatal("projection did not release its byte budget")
	}
	if _, err := module.ListArtifacts(ctx, client, testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) {
		t.Fatalf("concurrency budget error = %v", err)
	}
	module.base64.Release(module.config.MaxBase64InFlightBytes)
}
