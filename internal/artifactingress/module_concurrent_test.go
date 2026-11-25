package artifactingress

import (
	"bytes"
	"context"
	"encoding/base64"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestModuleConcurrentCompletionDuringReceiveReturnsSameArtifact(t *testing.T) {
	t.Parallel()
	for _, directReplay := range []bool{false, true} {
		name := "CAS recovery"
		if directReplay {
			name = "repository replay"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			module, repository, _ := newTestModule(t, 1024, nil)
			module.config.PersistenceTimeout = 10 * time.Second
			gate := &pausedVerifyingRepository{Repository: repository, reached: make(chan struct{}), resume: make(chan struct{}), directReplay: directReplay}
			module.repository = gate
			var release sync.Once
			unblock := func() { release.Do(func() { close(gate.resume) }) }
			defer unblock()
			content := modulePNG(t, 3, 2)
			created := createTestSession(t, module, EncodingRaw, "ingress-concurrent-completion-0001", "image/png")
			type uploadResult struct {
				session Session
				err     error
			}
			done := make(chan uploadResult, 1)
			go func() {
				completed, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(content)})
				done <- uploadResult{session: completed, err: err}
			}()
			select {
			case <-gate.reached:
			case <-time.After(5 * time.Second):
				t.Fatal("first upload did not reach the receiving CAS")
			}
			winner, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(content)})
			if err != nil || winner.Status != StatusCompleted {
				t.Fatalf("concurrent winner = %+v, error = %v", winner, err)
			}
			unblock()
			select {
			case result := <-done:
				if result.err != nil || result.session != winner {
					t.Fatalf("receiving upload after concurrent completion = %+v, error = %v; want %+v", result.session, result.err, winner)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("first upload did not observe concurrent completion")
			}
			if repository.transitions() != 3 {
				t.Fatalf("transitions = %d, want 3", repository.transitions())
			}
		})
	}
}

func TestModuleVerifyingReplayRejectsChangedContentBeforePublishing(t *testing.T) {
	t.Parallel()
	for _, encoding := range []Encoding{EncodingRaw, EncodingBase64} {
		t.Run(string(encoding), func(t *testing.T) {
			t.Parallel()
			repository := &memoryIngressRepository{failAvailableOnce: true}
			module, _, _ := newTestModule(t, 1024, repository)
			content := modulePNG(t, 3, 2)
			encode := func(value []byte) []byte {
				if encoding == EncodingBase64 {
					return []byte(base64.StdEncoding.EncodeToString(value))
				}
				return value
			}
			created := createTestSession(t, module, encoding, "ingress-verifying-replay-0001", "image/png")
			if _, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(encode(content))}); err == nil {
				t.Fatal("first upload should stop before its available commit")
			}
			before, err := module.GetSession(context.Background(), testClient(), created.Session.ID)
			if err != nil || before.Status != StatusVerifying {
				t.Fatalf("session before replay = %+v, error = %v", before, err)
			}
			changed, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(encode(modulePNG(t, 2, 3)))})
			if fault, ok := FaultFrom(err); !ok || fault.Kind != FaultConflict || fault.Code != "ingress_content_conflict" || changed.ID != "" {
				t.Fatalf("different verifying replay = %+v, error = %v; want content conflict", changed, err)
			}
			after, err := module.GetSession(context.Background(), testClient(), created.Session.ID)
			if err != nil || after != before || repository.transitions() != 2 {
				t.Fatalf("rejected replay changed session = %+v, error = %v, transitions = %d", after, err, repository.transitions())
			}
			completed, err := module.Upload(context.Background(), testClient(), UploadCommand{SessionID: created.Session.ID, Body: bytes.NewReader(encode(content))})
			if err != nil || completed.Status != StatusCompleted || completed.ArtifactID != before.ArtifactID || repository.transitions() != 3 {
				t.Fatalf("matching replay = %+v, error = %v, transitions = %d", completed, err, repository.transitions())
			}
		})
	}
}

// Hold the first receiving CAS until a second real upload has published the
// same session. Exercise both a repository's idempotent completion return and
// a stale CAS that the Module resolves through a fresh authoritative snapshot.
type pausedVerifyingRepository struct {
	Repository
	reached      chan struct{}
	resume       chan struct{}
	paused       atomic.Bool
	directReplay bool
}

func (repository *pausedVerifyingRepository) MarkVerifying(ctx context.Context, request MarkVerifyingRequest) (Session, error) {
	if repository.paused.CompareAndSwap(false, true) {
		close(repository.reached)
		select {
		case <-repository.resume:
		case <-ctx.Done():
			return Session{}, ctx.Err()
		}
		if repository.directReplay {
			current, err := repository.GetSession(ctx, testClient(), request.Session.ID)
			if err == nil && current.Status == StatusCompleted && current.SizeBytes == request.Stored.SizeBytes && current.ChecksumSHA256 == request.Stored.ChecksumSHA256 {
				return current, nil
			}
		}
	}
	return repository.Repository.MarkVerifying(ctx, request)
}
