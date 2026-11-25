package nativebridge

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/provider"
)

type transientTestSubscription struct {
	events chan provider.TransientOutputEvent
	once   sync.Once
}

func (s *transientTestSubscription) Events() <-chan provider.TransientOutputEvent { return s.events }
func (s *transientTestSubscription) Close() error                                 { s.once.Do(func() { close(s.events) }); return nil }

type transientTestSubscriber struct {
	sub *transientTestSubscription
	err error
}

func (s transientTestSubscriber) SubscribeTransientOutputs(context.Context, string, string) (provider.TransientOutputSubscription, error) {
	return s.sub, s.err
}

type transientTestCreator func(context.Context, intake.AuthenticatedClient, intake.CreateCommand) (intake.CreateResult, error)

func (f transientTestCreator) CreateJob(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
	return f(ctx, client, command)
}

func TestTransientReservationDrainsBeforeCompletionAndKeepsProjection(t *testing.T) {
	sub := &transientTestSubscription{events: make(chan provider.TransientOutputEvent, 1)}
	waiter := &Waiter{transientOutputs: transientTestSubscriber{sub: sub}, maxTransientBytes: 1 << 20}
	creator := transientTestCreator(func(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
		if !command.CanonicalRequest.SynchronousOutput || command.BeforeAcceptance == nil {
			t.Fatal("sync admission did not configure live output")
		}
		if err := command.BeforeAcceptance(ctx, "tenant", "job"); err != nil {
			return intake.CreateResult{}, err
		}
		// A single-slot transport must not block even when more than the old
		// 256-event channel capacity arrives before a terminal Job is polled.
		for i := 0; i < 300; i++ {
			sub.events <- provider.TransientOutputEvent{Output: provider.TransientOutputDescriptor{Position: i, URL: "https://example.test/image"}}
		}
		return intake.CreateResult{}, nil
	})
	done := make(chan error, 1)
	go func() {
		_, reservation, err := AcceptJob(context.Background(), creator, waiter, intake.AuthenticatedClient{}, intake.CreateCommand{})
		if err == nil {
			defer reservation.Release()
			_ = reservation.ProjectionContext(context.Background())
			_ = reservation.ProjectionContext(context.Background())
			if len(reservation.events) != 300 {
				err = errors.New("projection lost buffered output events")
			}
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("live output collector blocked")
	}
}

func TestTransientReservationRejectsRegistrationAndBoundsMemory(t *testing.T) {
	failure := errors.New("subscriber unavailable")
	waiter := &Waiter{permits: make(chan struct{}, 1), transientOutputs: transientTestSubscriber{err: failure}, maxTransientBytes: 4}
	creator := transientTestCreator(func(ctx context.Context, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, error) {
		return intake.CreateResult{}, command.BeforeAcceptance(ctx, "tenant", "job")
	})
	if _, reservation, err := AcceptJob(context.Background(), creator, waiter, intake.AuthenticatedClient{}, intake.CreateCommand{}); !errors.Is(err, failure) || reservation != nil || len(waiter.permits) != 0 {
		t.Fatalf("registration rejection did not release admission: %v", err)
	}
	sub := &transientTestSubscription{events: make(chan provider.TransientOutputEvent, 1)}
	waiter.transientOutputs = transientTestSubscriber{sub: sub}
	_, reservation, err := AcceptJob(context.Background(), creator, waiter, intake.AuthenticatedClient{}, intake.CreateCommand{})
	if err != nil {
		t.Fatal(err)
	}
	defer reservation.Release()
	sub.events <- provider.TransientOutputEvent{Output: provider.TransientOutputDescriptor{Base64: "too-large"}}
	_ = reservation.ProjectionContext(context.Background())
	if !errors.Is(reservation.outputErr, jobcontrol.ErrProjectionTooLarge) || len(reservation.events) != 0 {
		t.Fatal("live output retention exceeded its bound")
	}
}
