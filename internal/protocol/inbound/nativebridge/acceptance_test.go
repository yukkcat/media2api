package nativebridge_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
)

type acceptanceCreator func(context.Context, intake.AuthenticatedClient, intake.CreateCommand) (intake.CreateResult, error)

func (create acceptanceCreator) CreateJob(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	return create(ctx, client, command)
}

func TestAcceptanceReservesBeforeEveryNewSubmission(t *testing.T) {
	waiter := newWaiter(t, &sequenceReader{states: []job.Status{job.StatusSucceeded}}, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond})
	created := 0
	creator := acceptanceCreator(func(_ context.Context, _ intake.AuthenticatedClient, _ intake.CreateCommand) (intake.CreateResult, error) {
		created++
		return intake.CreateResult{Job: intake.JobSnapshot{ID: fmt.Sprintf("job-%d", created), Status: job.StatusQueued}}, nil
	})
	first, firstReservation, err := nativebridge.AcceptJob(context.Background(), creator, waiter, validClient(), intake.CreateCommand{SubmissionID: "same-client-key"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Job.ID != "job-1" {
		t.Fatalf("first Job = %q", first.Job.ID)
	}
	for _, key := range []string{"same-client-key", "same-client-key", "different-client-key"} {
		accepted, reserved, err := nativebridge.AcceptJob(context.Background(), creator, waiter, validClient(), intake.CreateCommand{SubmissionID: key})
		if !errors.Is(err, nativebridge.ErrCapacity) || reserved != nil || accepted.Job.ID != "" {
			t.Fatalf("key=%s accepted=%+v reservation=%v err=%v", key, accepted, reserved, err)
		}
	}
	if created != 1 {
		t.Fatalf("capacity rejection invoked Intake %d times", created)
	}
	firstReservation.Release()
	firstReservation.Release()
	second, secondReservation, err := nativebridge.AcceptJob(context.Background(), creator, waiter, validClient(), intake.CreateCommand{SubmissionID: "same-client-key"})
	if err != nil {
		t.Fatalf("fresh submission with a repeated key failed: %v", err)
	}
	defer secondReservation.Release()
	if second.Job.ID != "job-2" || created != 2 {
		t.Fatalf("repeated client key did not create a new Job: result=%+v created=%d", second, created)
	}
}

func TestAcceptanceReleasesCapacityOnIntakeFailure(t *testing.T) {
	waiter := newWaiter(t, &sequenceReader{states: []job.Status{job.StatusSucceeded}}, nativebridge.Config{MaxConcurrentWaiters: 1, Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond})
	failure := errors.New("database unavailable")
	creator := acceptanceCreator(func(_ context.Context, _ intake.AuthenticatedClient, _ intake.CreateCommand) (intake.CreateResult, error) {
		return intake.CreateResult{}, failure
	})
	for i := 0; i < 2; i++ {
		_, reserved, err := nativebridge.AcceptJob(context.Background(), creator, waiter, validClient(), intake.CreateCommand{})
		if !errors.Is(err, failure) || reserved != nil {
			t.Fatalf("reservation=%v error=%v", reserved, err)
		}
	}
}

func TestUnlimitedAcceptanceWaitAndRelease(t *testing.T) {
	waiter := newWaiter(t, &sequenceReader{states: []job.Status{job.StatusSucceeded}}, nativebridge.Config{Timeout: time.Second, MinimumPollInterval: time.Millisecond, MaximumPollInterval: 2 * time.Millisecond})
	failure := errors.New("intake unavailable")
	creator := acceptanceCreator(func(_ context.Context, _ intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
		if command.SubmissionID == "reject" {
			return intake.CreateResult{}, failure
		}
		return intake.CreateResult{Job: intake.JobSnapshot{ID: "new", Status: job.StatusQueued}}, nil
	})
	done := make(chan error, 1)
	go func() {
		accepted, reservation, err := nativebridge.AcceptJob(context.Background(), creator, waiter, validClient(), intake.CreateCommand{})
		if err == nil {
			_, err = reservation.Wait(context.Background(), validClient(), validClientProtocol(), accepted.Job.ID)
			reservation.Release()
			reservation.Release()
		}
		if err != nil {
			done <- err
			return
		}
		_, rejected, err := nativebridge.AcceptJob(context.Background(), creator, waiter, validClient(), intake.CreateCommand{SubmissionID: "reject"})
		if !errors.Is(err, failure) || rejected != nil {
			done <- fmt.Errorf("rejection reservation=%v error=%w", rejected, err)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("unlimited reservation blocked during acceptance or release")
	}
}
