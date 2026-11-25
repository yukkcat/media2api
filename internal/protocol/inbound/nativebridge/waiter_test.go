package nativebridge_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
)

func TestWaitReturnsTerminalJobAfterBoundedPolling(t *testing.T) {
	t.Parallel()

	reader := &sequenceReader{states: []job.Status{job.StatusQueued, job.StatusRunning, job.StatusSucceeded}}
	waiter := newWaiter(t, reader, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	})
	result, err := waiter.Wait(context.Background(), validClient(), validClientProtocol(), "job_terminal")
	if err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	if result.Snapshot.Status != job.StatusSucceeded || reader.calls != 3 {
		t.Fatalf("terminal result = %+v calls=%d", result.Snapshot, reader.calls)
	}
	if reader.clientProtocol != validClientProtocol() {
		t.Fatalf("Client Protocol identity = %+v", reader.clientProtocol)
	}
}

func TestWaitTimesOutWithoutCancelingJob(t *testing.T) {
	t.Parallel()

	reader := &sequenceReader{states: []job.Status{job.StatusProviderPending}}
	waiter := newWaiter(t, reader, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              8 * time.Millisecond,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	})
	_, err := waiter.Wait(context.Background(), validClient(), validClientProtocol(), "job_pending")
	if !errors.Is(err, nativebridge.ErrTimeout) {
		t.Fatalf("Wait() error = %v, want timeout", err)
	}
	if reader.calls < 1 {
		t.Fatal("Wait() did not inspect durable Job state")
	}
}

func TestWaitRejectsExcessWaiterWithoutQueueing(t *testing.T) {
	t.Parallel()

	reader := &blockingReader{entered: make(chan struct{}, 1), release: make(chan struct{})}
	waiter := newWaiter(t, reader, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	})
	firstDone := make(chan error, 1)
	go func() {
		_, err := waiter.Wait(context.Background(), validClient(), validClientProtocol(), "job_first")
		firstDone <- err
	}()
	select {
	case <-reader.entered:
	case <-time.After(time.Second):
		t.Fatal("first waiter did not enter Job reader")
	}
	if _, err := waiter.Wait(context.Background(), validClient(), validClientProtocol(), "job_second"); !errors.Is(err, nativebridge.ErrCapacity) {
		t.Fatalf("second Wait() error = %v, want capacity", err)
	}
	close(reader.release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Wait() error = %v", err)
	}
}

func TestCanceledWaitReleasesCapacityForTheNextRequest(t *testing.T) {
	t.Parallel()

	reader := &blockingReader{entered: make(chan struct{}, 1), release: make(chan struct{})}
	waiter := newWaiter(t, reader, nativebridge.Config{
		MaxConcurrentWaiters: 1,
		Timeout:              time.Second,
		MinimumPollInterval:  time.Millisecond,
		MaximumPollInterval:  2 * time.Millisecond,
	})

	ctx, cancel := context.WithCancel(context.Background())
	firstDone := make(chan error, 1)
	go func() {
		_, err := waiter.Wait(ctx, validClient(), validClientProtocol(), "job_canceled")
		firstDone <- err
	}()
	select {
	case <-reader.entered:
	case <-time.After(time.Second):
		t.Fatal("canceled waiter did not enter Job reader")
	}
	cancel()
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Wait() error = %v, want context.Canceled", err)
	}

	// The canceled request must release its permit even though the reader was
	// still in flight when the caller disconnected.
	close(reader.release)
	if _, err := waiter.Wait(context.Background(), validClient(), validClientProtocol(), "job_after_cancel"); err != nil {
		t.Fatalf("next Wait() error = %v; canceled waiter leaked capacity", err)
	}
}

func newWaiter(t *testing.T, reader nativebridge.JobReader, config nativebridge.Config) *nativebridge.Waiter {
	t.Helper()
	waiter, err := nativebridge.New(reader, config)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return waiter
}

func validClient() intake.AuthenticatedClient {
	return intake.AuthenticatedClient{
		TenantID: "ten_test", ClientKeyID: "ck_test",
	}
}

func validClientProtocol() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "test-client/v1"}
}

type sequenceReader struct {
	mu             sync.Mutex
	states         []job.Status
	calls          int
	clientProtocol intake.ClientProtocolIdentity
}

func (reader *sequenceReader) GetJob(_ context.Context, _ intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, _ string) (jobcontrol.Job, error) {
	reader.mu.Lock()
	defer reader.mu.Unlock()
	reader.clientProtocol = clientProtocol
	index := reader.calls
	if index >= len(reader.states) {
		index = len(reader.states) - 1
	}
	reader.calls++
	return jobcontrol.Job{Snapshot: intake.JobSnapshot{Status: reader.states[index]}}, nil
}

type blockingReader struct {
	entered chan struct{}
	release chan struct{}
}

func (reader *blockingReader) GetJob(ctx context.Context, _ intake.AuthenticatedClient, _ intake.ClientProtocolIdentity, _ string) (jobcontrol.Job, error) {
	reader.entered <- struct{}{}
	select {
	case <-reader.release:
		return jobcontrol.Job{Snapshot: intake.JobSnapshot{Status: job.StatusSucceeded}}, nil
	case <-ctx.Done():
		return jobcontrol.Job{}, ctx.Err()
	}
}
