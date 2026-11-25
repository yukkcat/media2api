package nativebridge_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	"github.com/yukkcat/media2api/internal/provider"
)

type progressFixture struct {
	read func(context.Context, string, string, string) ([]provider.ProgressEvent, error)
}

func (f progressFixture) ReadProgress(ctx context.Context, tenant, jobID, after string) ([]provider.ProgressEvent, error) {
	return f.read(ctx, tenant, jobID, after)
}

type deniedReader struct{}

func (deniedReader) GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error) {
	return jobcontrol.Job{}, jobcontrol.ErrNotFound
}

func TestLiveProgressIsAuthorizedAndEmittedBeforeCompletion(t *testing.T) {
	reader := &sequenceReader{states: []job.Status{job.StatusRunning, job.StatusSucceeded}}
	emitted := 0
	progress := progressFixture{read: func(_ context.Context, tenant, jobID, after string) ([]provider.ProgressEvent, error) {
		if reader.calls == 0 || tenant != validClient().TenantID || jobID != "job_stream" {
			t.Fatal("progress read without authorized job")
		}
		if after != "" {
			return nil, nil
		}
		return []provider.ProgressEvent{{Cursor: "1-0", Event: provider.StreamEvent{Data: []byte(`{"partial":true}`)}}}, nil
	}}
	w := newWaiter(t, reader, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: time.Millisecond, Progress: progress})
	result, err := w.WaitStream(context.Background(), validClient(), validClientProtocol(), "job_stream", func(provider.StreamEvent) error {
		if reader.calls != 1 {
			t.Fatal("partial was delayed until terminal state")
		}
		emitted++
		return nil
	})
	if err != nil || result.Snapshot.Status != job.StatusSucceeded || emitted != 1 {
		t.Fatalf("result=%+v err=%v emitted=%d", result, err, emitted)
	}
	w = newWaiter(t, deniedReader{}, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: time.Millisecond, Progress: progress})
	_, err = w.WaitStream(context.Background(), validClient(), validClientProtocol(), "job_other", func(provider.StreamEvent) error { t.Fatal("unauthorized event"); return nil })
	if !errors.Is(err, jobcontrol.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestProgressDeliveryFailureReleasesWaitCapacity(t *testing.T) {
	t.Parallel()

	reader := &sequenceReader{states: []job.Status{job.StatusRunning, job.StatusSucceeded}}
	progress := progressFixture{read: func(_ context.Context, _ string, _ string, cursor string) ([]provider.ProgressEvent, error) {
		if cursor != "" {
			return nil, nil
		}
		return []provider.ProgressEvent{{Cursor: "1", Event: provider.StreamEvent{Data: []byte(`{"partial":true}`)}}}, nil
	}}
	waiter := newWaiter(t, reader, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
		Progress:             progress,
	})
	deliveryErr := errors.New("client stream closed")
	if _, err := waiter.WaitStream(context.Background(), validClient(), validClientProtocol(), "job_stream", func(provider.StreamEvent) error {
		return deliveryErr
	}); !errors.Is(err, deliveryErr) {
		t.Fatalf("WaitStream() error = %v, want delivery error", err)
	}
	if _, err := waiter.Wait(context.Background(), validClient(), validClientProtocol(), "job_after_stream_error"); err != nil {
		t.Fatalf("next Wait() error = %v; stream failure leaked capacity", err)
	}
}
