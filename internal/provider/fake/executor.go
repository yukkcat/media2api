package fake

import (
	"context"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/provider"
)

// AdapterRevision is the immutable behavior identity for the in-process fake
// Provider Adapter used by kernel and persistence tests.
const AdapterRevision = "fake/v1"

type Executor struct {
	mu sync.Mutex

	Submission     provider.Submission
	PollResult     provider.PollResult
	Cancellation   provider.Cancellation
	Reconciliation provider.Reconciliation
	Capability     provider.CapabilityDecision

	plans           []provider.CapabilitySnapshot
	submissions     []provider.ExecutionSnapshot
	polls           []provider.OperationContext
	cancels         []provider.OperationContext
	reconciliations []provider.ReconciliationRequest
}

// PlanSubmission is the default credential-free planner for the test
// Provider Adapter. The fake accepts every valid Canonical Request so route
// selection tests can focus on persistence and scheduling behavior.
func PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	if snapshot.Protocol != "" && snapshot.Protocol != "FAKE" {
		return provider.UnsupportedCapability("provider.protocol", "The frozen Provider Route does not use the Fake Adapter")
	}
	if snapshot.AdapterRevision != AdapterRevision {
		return provider.UnsupportedCapability("provider.adapter_revision", "The frozen Provider Route does not use the deployed Fake Adapter revision")
	}
	if snapshot.TemplateRevision != "" {
		return provider.UnsupportedCapability("provider.template_revision", "The built-in Fake Adapter does not use a Protocol Template")
	}
	return provider.LosslessCapability()
}

func (e *Executor) PlanSubmission(snapshot provider.CapabilitySnapshot) provider.CapabilityDecision {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.plans = append(e.plans, snapshot)
	if decision := PlanSubmission(snapshot); !decision.IsLossless() {
		return decision
	}
	if e.Capability.Disposition == "" {
		return provider.LosslessCapability()
	}
	return e.Capability
}

func (e *Executor) Submit(ctx context.Context, attempt provider.ExecutionSnapshot) provider.Submission {
	if err := ctx.Err(); err != nil {
		return provider.Submission{
			Disposition: provider.SubmissionNotSent,
			Failure:     contextFailure(err),
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.submissions = append(e.submissions, attempt)
	return e.Submission
}

func (e *Executor) Poll(ctx context.Context, operation provider.OperationContext) provider.PollResult {
	if err := ctx.Err(); err != nil {
		return provider.PollResult{Disposition: provider.PollPending, RetryAfter: time.Second}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.polls = append(e.polls, operation)
	return e.PollResult
}

func (e *Executor) Cancel(ctx context.Context, operation provider.OperationContext) provider.Cancellation {
	if err := ctx.Err(); err != nil {
		return provider.Cancellation{
			Disposition: provider.CancellationNotSent,
			Failure:     contextFailure(err),
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.cancels = append(e.cancels, operation)
	return e.Cancellation
}

func (e *Executor) Reconcile(ctx context.Context, request provider.ReconciliationRequest) provider.Reconciliation {
	if err := ctx.Err(); err != nil {
		return provider.NewReviewRequired("context_canceled_before_reconciliation", err.Error())
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	e.reconciliations = append(e.reconciliations, request)
	return e.Reconciliation
}

func contextFailure(err error) *provider.Failure {
	return &provider.Failure{
		Class:      provider.FailureCanceled,
		Code:       "context_canceled_before_exchange",
		Message:    err.Error(),
		Retry:      provider.RetrySameAttempt,
		Liability:  provider.LiabilityNone,
		Stage:      provider.ExchangeBeforeRequestWrite,
		RetryAfter: 0,
	}
}

func (e *Executor) SubmissionCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.submissions)
}

func (e *Executor) PlanCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.plans)
}

func (e *Executor) PollCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.polls)
}

func (e *Executor) CancellationCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.cancels)
}

func (e *Executor) ReconciliationCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.reconciliations)
}
