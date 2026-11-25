package jobcontrol

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	artifactstore "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestArtifactURLRejectsSignerSuccessAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	signer := projectionURLSignerFunc(func(ctx context.Context, _ string, ttl time.Duration) (artifactstore.SignedURL, error) {
		assertProjectionContextDeadline(t, ctx, artifactSigningTimeout)
		cancel()
		return artifactstore.SignedURL{URL: "https://cdn.example.test/late.png", ExpiresAt: fixedClock{}.Now().Add(ttl)}, nil
	})
	module, err := NewModule(&recordingRepository{artifacts: []Artifact{validArtifact([]byte("image"))}}, &recordingObjects{}, &testkit.SequenceIDs{}, fixedClock{}, Config{URLSigner: signer})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := module.ListArtifacts(ctx, testClient(), testClientProtocol(), testJobID, ProjectionURL); !errors.Is(err, context.Canceled) {
		t.Fatalf("late signed URL returned: %v", err)
	}
}

func TestArtifactBase64CancellationClosesReaderOnceAndReleasesCapacity(t *testing.T) {
	payload := []byte("image")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := &cancelProjectionReader{cancel: cancel, closed: make(chan struct{})}
	reader := projectionObjectReaderFunc(func(ctx context.Context, _ string) (io.ReadCloser, error) {
		assertProjectionContextDeadline(t, ctx, artifactReadTimeout)
		return stream, nil
	})
	module, err := NewModule(&recordingRepository{artifacts: []Artifact{validArtifact(payload)}}, reader, &testkit.SequenceIDs{}, fixedClock{}, Config{
		MaxBase64ArtifactBytes: 5, MaxBase64TotalBytes: 5, MaxBase64InFlightBytes: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := module.ListArtifacts(ctx, testClient(), testClientProtocol(), testJobID, ProjectionBase64); !errors.Is(err, ErrProjectionUnavailable) {
		t.Fatalf("canceled stream delivered bytes: %v", err)
	}
	if got := stream.closes.Load(); got != 1 {
		t.Fatalf("canceled stream closed %d times", got)
	}
	module.objects = &recordingObjects{values: map[string][]byte{"objects/result.png": payload}}
	result, err := module.ListArtifacts(t.Context(), testClient(), testClientProtocol(), testJobID, ProjectionBase64)
	if err != nil {
		t.Fatalf("canceled read leaked projection capacity: %v", err)
	}
	result.Release()
}

func assertProjectionContextDeadline(t *testing.T, ctx context.Context, limit time.Duration) {
	t.Helper()
	deadline, bounded := ctx.Deadline()
	if !bounded || time.Until(deadline) > limit || time.Until(deadline) <= 0 {
		t.Fatalf("Artifact operation is not bounded by %s", limit)
	}
}

type projectionURLSignerFunc func(context.Context, string, time.Duration) (artifactstore.SignedURL, error)

func (sign projectionURLSignerFunc) PresignGet(ctx context.Context, key string, ttl time.Duration) (artifactstore.SignedURL, error) {
	return sign(ctx, key, ttl)
}

type projectionObjectReaderFunc func(context.Context, string) (io.ReadCloser, error)

func (read projectionObjectReaderFunc) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	return read(ctx, key)
}

type cancelProjectionReader struct {
	cancel context.CancelFunc
	closed chan struct{}
	closes atomic.Int32
}

func (reader *cancelProjectionReader) Read([]byte) (int, error) {
	reader.cancel()
	<-reader.closed
	return 0, context.Canceled
}

func (reader *cancelProjectionReader) Close() error {
	if reader.closes.Add(1) == 1 {
		close(reader.closed)
	}
	return nil
}
