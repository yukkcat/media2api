package jobcontrol

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	artifactstore "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/platform/objectstore"
	objectstores3 "github.com/yukkcat/media2api/internal/platform/objectstore/s3"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestCloudArtifactURLDoesNotFallBackToLocal(t *testing.T) {
	router, requests, payload := newCloudRouter(t)
	value := seedCloudRouter(t, router, payload)
	module, err := NewModule(&recordingRepository{artifacts: []Artifact{value}}, router, &testkit.SequenceIDs{}, clock.System{}, Config{
		ObjectStoreName: "local", SignedURLTTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := module.ListArtifacts(t.Context(), testClient(), testClientProtocol(), testJobID, ProjectionURL)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Release()
	if len(result.Artifacts) != 1 {
		t.Fatalf("projected artifacts = %d", len(result.Artifacts))
	}
	parsed, err := url.Parse(result.Artifacts[0].URL)
	if err != nil || parsed.Host != "archive.example.test" {
		t.Fatalf("signed URL = %q, want cloud host (err=%v)", result.Artifacts[0].URL, err)
	}
	if requests.Load() != 0 {
		t.Fatalf("cloud URL signing unnecessarily probed object bytes %d times", requests.Load())
	}
}

func TestCloudArtifactBase64DoesNotFallBackToLocal(t *testing.T) {
	router, requests, payload := newCloudRouter(t)
	value := seedCloudRouter(t, router, payload)
	module, err := NewModule(&recordingRepository{artifacts: []Artifact{value}}, router, &testkit.SequenceIDs{}, clock.System{}, Config{
		ObjectStoreName: "local", MaxBase64ArtifactBytes: int64(len(payload)), MaxBase64TotalBytes: int64(len(payload)),
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := module.ListArtifacts(t.Context(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if !errors.Is(err, ErrProjectionUnavailable) || len(result.Artifacts) != 0 || requests.Load() == 0 {
		t.Fatalf("unavailable cloud result returned bytes: artifacts=%+v err=%v probes=%d", result.Artifacts, err, requests.Load())
	}
}

func newCloudRouter(t *testing.T) (*objectstore.Router, *atomic.Int64, []byte) {
	t.Helper()
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>unavailable in test</Message></Error>`)
	}))
	t.Cleanup(server.Close)
	payload := []byte("verified archived image")
	config := objectstore.Config{
		LocalRoot:           t.TempDir(),
		LocalPublicEndpoint: "https://local.example.test",
		LocalSigningKey:     []byte("test-local-signing-key"),
		Profiles: map[string]objectstores3.Config{
			"archive": {
				Endpoint: server.URL, PublicEndpoint: "https://archive.example.test", Bucket: "media2api",
				AccessKey: "test-access", SecretKey: "test-secret", Region: "us-east-1", PathStyle: true,
			},
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	router, err := objectstore.NewRouter(ctx, func(context.Context) (objectstore.Config, error) { return config, nil })
	if err != nil {
		t.Fatal(err)
	}
	return router, &requests, payload
}

func seedCloudRouter(t *testing.T, router *objectstore.Router, payload []byte) Artifact {
	t.Helper()
	value := validArtifact(payload)
	value.Store = "profile:archive"
	value.ObjectKey = "objects/archive.png"
	stored, err := router.Put(t.Context(), artifactstore.PutRequest{
		Key: value.ObjectKey, Body: bytes.NewReader(payload), MaxBytes: int64(len(payload)),
	})
	if err != nil || stored.SizeBytes != int64(len(payload)) || stored.ChecksumSHA256 != value.ChecksumSHA256 {
		t.Fatalf("seed local replica: stored=%+v err=%v", stored, err)
	}
	return value
}
