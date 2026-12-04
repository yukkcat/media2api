// Package nativebridge adapts Media2API's durable Job lifecycle to bounded
// synchronous client protocols. Waiting is only a presentation concern: a
// timeout or caller disconnect never cancels the underlying Job.
package nativebridge

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"time"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/provider"
)

var (
	ErrCapacity = errors.New("native protocol wait capacity is exhausted")
	ErrTimeout  = errors.New("native protocol wait timed out")
)

type JobReader interface {
	GetJob(context.Context, intake.AuthenticatedClient, intake.ClientProtocolIdentity, string) (jobcontrol.Job, error)
}

type Config struct {
	MaxConcurrentWaiters    int
	Timeout                 time.Duration
	TimeoutResolver         func(context.Context) time.Duration
	MinimumPollInterval     time.Duration
	MaximumPollInterval     time.Duration
	Progress                provider.ProgressReader
	TransientOutputs        provider.TransientOutputSubscriber
	MaxTransientOutputBytes int64
}

type Waiter struct {
	jobs              JobReader
	permits           chan struct{}
	timeout           time.Duration
	timeoutResolver   func(context.Context) time.Duration
	minimumPoll       time.Duration
	maximumPoll       time.Duration
	progress          provider.ProgressReader
	transientOutputs  provider.TransientOutputSubscriber
	maxTransientBytes int64
}

func New(jobs JobReader, config Config) (*Waiter, error) {
	if jobs == nil {
		return nil, fmt.Errorf("Job reader is required")
	}
	if config.MaxConcurrentWaiters < 0 {
		return nil, fmt.Errorf("maximum concurrent native waiters must not be negative")
	}
	if config.Timeout <= 0 {
		return nil, fmt.Errorf("native wait timeout must be positive")
	}
	if config.MinimumPollInterval <= 0 || config.MaximumPollInterval < config.MinimumPollInterval {
		return nil, fmt.Errorf("native wait poll intervals are invalid")
	}
	if config.MinimumPollInterval >= config.Timeout {
		return nil, fmt.Errorf("native wait minimum poll interval must be shorter than its timeout")
	}
	var permits chan struct{}
	if config.MaxTransientOutputBytes == 0 {
		config.MaxTransientOutputBytes = 64 << 20
	}
	if config.MaxTransientOutputBytes < 1 {
		return nil, fmt.Errorf("transient output byte limit must be positive")
	}
	if config.MaxConcurrentWaiters > 0 {
		permits = make(chan struct{}, config.MaxConcurrentWaiters)
	}
	return &Waiter{
		jobs:              jobs,
		permits:           permits,
		timeout:           config.Timeout,
		timeoutResolver:   config.TimeoutResolver,
		minimumPoll:       config.MinimumPollInterval,
		maximumPoll:       config.MaximumPollInterval,
		progress:          config.Progress,
		transientOutputs:  config.TransientOutputs,
		maxTransientBytes: config.MaxTransientOutputBytes,
	}, nil
}

// Wait returns a terminal durable Job or a bridge-only error. It does not call
// cancellation and therefore cannot turn a disconnected native request into a
// provider-side cancellation or release channel capacity prematurely.
func (waiter *Waiter) Wait(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string) (jobcontrol.Job, error) {
	return waiter.wait(ctx, client, clientProtocol, jobID, nil)
}

// WaitStream observes progress after every authorized Job read. It shares the
// normal wait capacity and deadline; disconnecting never cancels a durable Job.
func (waiter *Waiter) WaitStream(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, emit func(provider.StreamEvent) error) (jobcontrol.Job, error) {
	return waiter.wait(ctx, client, clientProtocol, jobID, emit)
}

func (waiter *Waiter) wait(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, emit func(provider.StreamEvent) error) (jobcontrol.Job, error) {
	if waiter.permits != nil {
		select {
		case waiter.permits <- struct{}{}:
			defer func() { <-waiter.permits }()
		default:
			return jobcontrol.Job{}, ErrCapacity
		}
	}
	return waiter.waitReserved(ctx, client, clientProtocol, jobID, emit)
}

func (waiter *Waiter) waitReserved(ctx context.Context, client intake.AuthenticatedClient, clientProtocol intake.ClientProtocolIdentity, jobID string, emit func(provider.StreamEvent) error) (jobcontrol.Job, error) {
	timeout := waiter.timeout
	if waiter.timeoutResolver != nil {
		if resolved := waiter.timeoutResolver(ctx); resolved > waiter.minimumPoll {
			timeout = resolved
		}
	}
	waitContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	interval := waiter.minimumPoll
	cursor := ""
	for attempt := 0; ; attempt++ {
		current, err := waiter.jobs.GetJob(waitContext, client, clientProtocol, jobID)
		if err != nil {
			if ctx.Err() != nil {
				return jobcontrol.Job{}, ctx.Err()
			}
			if waitContext.Err() != nil {
				return jobcontrol.Job{}, ErrTimeout
			}
			return jobcontrol.Job{}, err
		}
		if emit != nil && waiter.progress != nil {
			for {
				events, progressErr := waiter.progress.ReadProgress(waitContext, client.TenantID, jobID, cursor)
				// A cache outage does not affect the durable Job. Its final result is
				// still available from the durable completion.
				if progressErr != nil {
					break
				}
				for _, event := range events {
					if err := emit(event.Event); err != nil {
						return jobcontrol.Job{}, err
					}
					cursor = event.Cursor
				}
				if len(events) < 32 {
					break
				}
			}
		}
		if current.Snapshot.Status.IsTerminal() {
			return current, nil
		}

		delay := jitteredDelay(jobID, attempt, interval, waiter.maximumPoll)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-waitContext.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			if ctx.Err() != nil {
				return jobcontrol.Job{}, ctx.Err()
			}
			return jobcontrol.Job{}, ErrTimeout
		}
		if emit == nil && interval < waiter.maximumPoll {
			interval *= 2
			if interval > waiter.maximumPoll {
				interval = waiter.maximumPoll
			}
		}
	}
}

// Stable per-Job jitter prevents many native requests admitted in the same
// scheduler wave from polling PostgreSQL on exactly the same boundaries.
func jitteredDelay(jobID string, attempt int, base, maximum time.Duration) time.Duration {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(jobID))
	_, _ = hash.Write([]byte(strconv.Itoa(attempt)))
	percent := int64(90 + hash.Sum32()%21)
	delay := time.Duration(int64(base) / 100 * percent)
	if delay < time.Millisecond && base >= time.Millisecond {
		delay = time.Millisecond
	}
	if delay > maximum {
		return maximum
	}
	return delay
}
