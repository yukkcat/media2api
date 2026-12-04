package nativebridge

import (
	"context"
	"sync"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	"github.com/yukkcat/media2api/internal/provider"
)

// Reservation owns synchronous presentation capacity for one newly accepted
// durable Job. Each POST gets its own reservation and Job.
type Reservation struct {
	waiter      *Waiter
	once        sync.Once
	transient   provider.TransientOutputSubscription
	events      []provider.TransientOutputEvent
	bytes       int64
	outputErr   error
	outputsOnce sync.Once
	outputsDone chan struct{}
}

// AcceptJob reserves wait capacity before durable acceptance. A full wait pool
// is reported as capacity exhaustion; it never turns a client retry into a
// replay of an earlier Job.
func AcceptJob(ctx context.Context, creator intake.Creator, waiter *Waiter, client intake.AuthenticatedClient, command intake.CreateCommand) (intake.CreateResult, *Reservation, error) {
	if err := ctx.Err(); err != nil {
		return intake.CreateResult{}, nil, err
	}
	// A nil permit channel is the explicit unlimited mode used by the API
	// process. It must remain reservable; a select with a nil channel would
	// otherwise block every new request.
	reservation := &Reservation{waiter: waiter}
	if waiter.permits != nil {
		select {
		case waiter.permits <- struct{}{}:
		default:
			// A full synchronous wait pool is a capacity response. It does not
			// create or reuse a durable Job.
			return intake.CreateResult{}, nil, ErrCapacity
		}
	}
	command.CanonicalRequest.SynchronousOutput = true
	previous := command.BeforeAcceptance
	command.BeforeAcceptance = func(ctx context.Context, tenantID, jobID string) error {
		if previous != nil {
			if err := previous(ctx, tenantID, jobID); err != nil {
				return err
			}
		}
		if waiter.transientOutputs == nil {
			return nil
		}
		subscription, err := waiter.transientOutputs.SubscribeTransientOutputs(ctx, tenantID, jobID)
		if err != nil {
			return err
		}
		reservation.transient = subscription
		reservation.outputsDone = make(chan struct{})
		go reservation.collectTransientOutputs()
		return nil
	}
	accepted, err := creator.CreateJob(ctx, client, command)
	if accepted.Job.ID != "" {
		clienthttp.BindExchangeJob(ctx, accepted.Job.ID)
	}
	if err != nil {
		reservation.Release()
		return intake.CreateResult{}, nil, err
	}
	return accepted, reservation, nil
}

// Release is idempotent and does not change the durable Job or provider permit.
func (reservation *Reservation) Release() {
	if reservation == nil {
		return
	}
	reservation.once.Do(func() {
		reservation.finishTransientOutputs()
		if reservation.waiter.permits != nil {
			<-reservation.waiter.permits
		}
	})
}

func (reservation *Reservation) ProjectionContext(ctx context.Context) context.Context {
	reservation.finishTransientOutputs()
	if reservation.outputErr != nil {
		return jobcontrol.WithTransientOutputError(ctx, reservation.outputErr)
	}
	return jobcontrol.WithTransientOutputs(ctx, reservation.events)
}

func (reservation *Reservation) collectTransientOutputs() {
	defer close(reservation.outputsDone)
	for event := range reservation.transient.Events() {
		if reservation.outputErr != nil {
			continue
		}
		size := int64(len(event.Output.Base64) + len(event.Output.URL))
		if len(reservation.events) >= 4096 || size > reservation.waiter.maxTransientBytes-reservation.bytes {
			reservation.outputErr = jobcontrol.ErrProjectionTooLarge
			reservation.events = nil
			continue
		}
		reservation.bytes += size
		reservation.events = append(reservation.events, event)
	}
}

func (reservation *Reservation) finishTransientOutputs() {
	reservation.outputsOnce.Do(func() {
		if reservation.transient != nil {
			_ = reservation.transient.Close()
			<-reservation.outputsDone
		}
	})
}

func (reservation *Reservation) Wait(ctx context.Context, client intake.AuthenticatedClient, protocol intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	return reservation.WaitStream(ctx, client, protocol, jobID, nil)
}

func (reservation *Reservation) WaitStream(ctx context.Context, client intake.AuthenticatedClient, protocol intake.ClientProtocolIdentity, jobID string, emit func(provider.StreamEvent) error) (jobcontrol.Job, error) {
	return reservation.waiter.waitReserved(ctx, client, protocol, jobID, emit)
}
