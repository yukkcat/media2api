package fake

import (
	"context"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestExecutorRecordsCalls(t *testing.T) {
	t.Parallel()

	executor := &Executor{
		Submission: provider.Submission{
			Disposition: provider.SubmissionAccepted,
			Remote:      &provider.RemoteOperation{ID: "remote_1"},
		},
		PollResult: provider.PollResult{Disposition: provider.PollPending},
		Cancellation: provider.Cancellation{
			Disposition: provider.CancellationConfirmed,
		},
		Reconciliation: provider.Reconciliation{
			Disposition: provider.ReconciliationPending,
			Remote:      &provider.RemoteOperation{ID: "remote_1"},
		},
	}
	attempt := validSnapshot()
	operation := provider.OperationContext{
		Execution: attempt,
		Remote:    provider.RemoteOperation{ID: "remote_1"},
	}

	if result := executor.Submit(context.Background(), attempt); result.Disposition != provider.SubmissionAccepted {
		t.Fatalf("Submit() disposition = %s", result.Disposition)
	}
	if result := executor.Poll(context.Background(), operation); result.Disposition != provider.PollPending {
		t.Fatalf("Poll() disposition = %s", result.Disposition)
	}
	if result := executor.Cancel(context.Background(), operation); result.Disposition != provider.CancellationConfirmed {
		t.Fatalf("Cancel() disposition = %s", result.Disposition)
	}
	if result := executor.Reconcile(context.Background(), provider.ReconciliationRequest{
		Execution: attempt,
		Remote:    &operation.Remote,
	}); result.Disposition != provider.ReconciliationPending {
		t.Fatalf("Reconcile() disposition = %s", result.Disposition)
	}

	if executor.SubmissionCount() != 1 || executor.PollCount() != 1 || executor.CancellationCount() != 1 || executor.ReconciliationCount() != 1 {
		t.Fatalf("unexpected call counts: submit=%d poll=%d cancel=%d reconcile=%d", executor.SubmissionCount(), executor.PollCount(), executor.CancellationCount(), executor.ReconciliationCount())
	}
}

func TestExecutorHonorsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	executor := &Executor{}
	result := executor.Submit(ctx, validSnapshot())
	if result.Disposition != provider.SubmissionNotSent {
		t.Fatalf("Submit() disposition = %s, want %s", result.Disposition, provider.SubmissionNotSent)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("canceled result is invalid: %v", err)
	}
	if executor.SubmissionCount() != 0 {
		t.Fatal("canceled submission must not be recorded")
	}
}

func validSnapshot() provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{
		TenantID:               "tenant_1",
		JobID:                  "job_1",
		AttemptID:              "att_1",
		ChannelID:              "chn_1",
		CredentialID:           "cred_1",
		UpstreamModelID:        "upstream-image-1",
		AdapterRevision:        AdapterRevision,
		ProviderIdempotencyKey: "attempt-att_1",
		Request: media.Request{
			RequestID:     "req_1",
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-pro",
			Prompt:        "test image",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}
