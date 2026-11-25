package postgres

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/media"
	localstore "github.com/yukkcat/media2api/internal/platform/objectstore/local"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestPostgresArtifactIngressCompletesRawAndBase64PNG(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewArtifactIngressRepository(fixture.pool, ArtifactIngressRepositoryConfig{
		LockTimeout: 15 * time.Second, StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewArtifactIngressRepository() error = %v", err)
	}
	store, err := localstore.New(t.TempDir())
	if err != nil {
		t.Fatalf("local store: %v", err)
	}
	validator, err := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 1_000_000, MaxDimension: 4_096})
	if err != nil {
		t.Fatalf("image validator: %v", err)
	}
	module, err := artifactingress.NewModule(repository, store, validator, idgen.NewULIDGenerator(fixtureClock(fixture)), fixtureClock(fixture), artifactingress.Config{
		StoreName: "local", RawMaxBytes: 1 << 20, Base64MaxBytes: 1 << 20,
		SessionTTL: time.Hour, ArtifactRetention: 24 * time.Hour, PersistenceTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	pngBytes := ingressPNG(t, 3, 2)
	for _, test := range []struct {
		name     string
		encoding artifactingress.Encoding
		body     []byte
	}{
		{name: "raw", encoding: artifactingress.EncodingRaw, body: pngBytes},
		{name: "base64", encoding: artifactingress.EncodingBase64, body: []byte(base64.StdEncoding.EncodeToString(pngBytes))},
	} {
		t.Run(test.name, func(t *testing.T) {
			created, err := module.CreateSession(context.Background(), fixture.client, artifactingress.CreateCommand{
				IdempotencyScope: "/v1/artifacts/ingress", IdempotencyKey: "ingress-pg-" + test.name + "-0001",
				Encoding: test.encoding, MediaKind: media.KindImage, MediaType: "image/png",
			})
			if err != nil {
				t.Fatalf("CreateSession() error = %v", err)
			}
			completed, err := module.Upload(context.Background(), fixture.client, artifactingress.UploadCommand{
				SessionID: created.Session.ID, Body: bytes.NewReader(test.body),
			})
			if err != nil {
				t.Fatalf("Upload() error = %v", err)
			}
			if completed.Status != artifactingress.StatusCompleted || completed.ArtifactStatus != artifact.ContentAvailable ||
				completed.SizeBytes != int64(len(pngBytes)) || completed.Width != 3 || completed.Height != 2 {
				t.Fatalf("completed Session = %+v", completed)
			}
			replayed, err := module.CreateSession(context.Background(), fixture.client, artifactingress.CreateCommand{
				IdempotencyScope: "/v1/artifacts/ingress", IdempotencyKey: "ingress-pg-" + test.name + "-0001",
				Encoding: test.encoding, MediaKind: media.KindImage, MediaType: "image/png",
			})
			if err != nil || !replayed.Replayed || replayed.Session.ID != created.Session.ID {
				t.Fatalf("idempotent replay = %+v, error = %v", replayed, err)
			}
		})
	}
	var sessions, artifacts, events int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM artifact_ingress_sessions`).Scan(&sessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM artifacts WHERE kind = 'INPUT'`).Scan(&artifacts); err != nil {
		t.Fatalf("count artifacts: %v", err)
	}
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM artifact_ingress_events`).Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if sessions != 2 || artifacts != 2 || events != 8 {
		t.Fatalf("Ingress facts = sessions:%d artifacts:%d events:%d, want 2/2/8", sessions, artifacts, events)
	}
}

func TestPostgresArtifactIngressConcurrentSameSessionIsLossless(t *testing.T) {
	fixture := newIntegrationFixture(t)
	repository, err := NewArtifactIngressRepository(fixture.pool, ArtifactIngressRepositoryConfig{
		LockTimeout: 15 * time.Second, StatementTimeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewArtifactIngressRepository() error = %v", err)
	}
	store, err := localstore.New(t.TempDir())
	if err != nil {
		t.Fatalf("local store: %v", err)
	}
	validator, _ := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 1_000_000, MaxDimension: 4_096})
	clock := fixtureClock(fixture)
	module, err := artifactingress.NewModule(repository, store, validator, idgen.NewULIDGenerator(clock), clock, artifactingress.Config{
		StoreName: "local", RawMaxBytes: 1 << 20, Base64MaxBytes: 1 << 20,
		SessionTTL: time.Hour, ArtifactRetention: 24 * time.Hour, PersistenceTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	pngBytes := ingressPNG(t, 4, 4)
	created, err := module.CreateSession(context.Background(), fixture.client, artifactingress.CreateCommand{
		IdempotencyScope: "/v1/artifacts/ingress", IdempotencyKey: "ingress-pg-concurrent-0001",
		Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: "image/png",
	})
	if err != nil {
		t.Fatalf("CreateSession() error = %v", err)
	}
	const workers = 12
	start := make(chan struct{})
	results := make(chan error, workers)
	var wait sync.WaitGroup
	wait.Add(workers)
	for range workers {
		go func() {
			defer wait.Done()
			<-start
			_, uploadErr := module.Upload(context.Background(), fixture.client, artifactingress.UploadCommand{
				SessionID: created.Session.ID, Body: bytes.NewReader(pngBytes),
			})
			results <- uploadErr
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	for err := range results {
		if err != nil && !errors.Is(err, artifactingress.ErrStateConflict) {
			if fault, ok := artifactingress.FaultFrom(err); ok {
				t.Logf("concurrent ingress fault code=%s cause=%v", fault.Code, fault.Cause)
			}
			t.Errorf("concurrent Upload() error = %v", err)
		}
	}
	final, err := module.GetSession(context.Background(), fixture.client, created.Session.ID)
	if err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}
	if final.Status != artifactingress.StatusCompleted || final.SizeBytes != int64(len(pngBytes)) {
		t.Fatalf("final Session = %+v", final)
	}
	var eventCount int
	if err := fixture.pool.QueryRow(context.Background(), `SELECT count(*) FROM artifact_ingress_events WHERE session_id = $1`,
		mustRawIngressID(t, created.Session.ID)).Scan(&eventCount); err != nil {
		t.Fatalf("count concurrent events: %v", err)
	}
	if eventCount != 4 {
		t.Fatalf("concurrent event count = %d, want 4", eventCount)
	}
}

func fixtureClock(fixture integrationFixture) *testkit.ManualClock {
	var now time.Time
	if err := fixture.pool.QueryRow(context.Background(), `SELECT clock_timestamp()`).Scan(&now); err != nil {
		panic(err)
	}
	return testkit.NewManualClock(now.UTC())
}

func ingressPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	imageValue := image.NewRGBA(image.Rect(0, 0, width, height))
	imageValue.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, imageValue); err != nil {
		t.Fatalf("encode PNG: %v", err)
	}
	return buffer.Bytes()
}

func mustRawIngressID(t *testing.T, public string) string {
	t.Helper()
	value, err := databaseID(public, idPrefixIngress)
	if err != nil {
		t.Fatalf("decode Ingress ID: %v", err)
	}
	return value
}
