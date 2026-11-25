package provider

import (
	"context"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestResolveExecutorUsesPurposeAwareResolver(t *testing.T) {
	t.Parallel()

	snapshot := validResolutionSnapshot()
	var received ResolutionRequest
	resolver := PurposeAwareExecutorResolverFunc(func(_ context.Context, request ResolutionRequest) (Executor, error) {
		received = request
		return nil, nil
	})
	request := ResolutionRequest{Purpose: ResolutionCancel, Execution: snapshot}
	if _, err := ResolveExecutor(context.Background(), resolver, request); err != nil {
		t.Fatalf("ResolveExecutor() error = %v", err)
	}
	if received.Purpose != ResolutionCancel || received.Execution.AttemptID != snapshot.AttemptID {
		t.Fatalf("resolver request = %#v", received)
	}
}

func TestResolveExecutorKeepsLegacyResolverCompatible(t *testing.T) {
	t.Parallel()

	snapshot := validResolutionSnapshot()
	calls := 0
	resolver := ExecutorResolverFunc(func(_ context.Context, received ExecutionSnapshot) (Executor, error) {
		calls++
		if received.AttemptID != snapshot.AttemptID {
			t.Fatalf("Attempt ID = %q, want %q", received.AttemptID, snapshot.AttemptID)
		}
		return nil, nil
	})
	if _, err := ResolveExecutor(context.Background(), resolver, ResolutionRequest{
		Purpose:   ResolutionPoll,
		Execution: snapshot,
	}); err != nil {
		t.Fatalf("ResolveExecutor() error = %v", err)
	}
	if calls != 1 {
		t.Fatalf("legacy resolver calls = %d, want 1", calls)
	}
}

func TestResolveExecutorRejectsMissingPurposeBeforeResolverCall(t *testing.T) {
	t.Parallel()

	calls := 0
	resolver := ExecutorResolverFunc(func(context.Context, ExecutionSnapshot) (Executor, error) {
		calls++
		return nil, nil
	})
	_, err := ResolveExecutor(context.Background(), resolver, ResolutionRequest{Execution: validResolutionSnapshot()})
	if !errors.Is(err, ErrExecutorUnavailable) {
		t.Fatalf("ResolveExecutor() error = %v, want unavailable", err)
	}
	if calls != 0 {
		t.Fatalf("resolver calls = %d, want 0", calls)
	}
}

func TestPurposeAwareResolverLegacyEntryPointIsSubmit(t *testing.T) {
	t.Parallel()

	var purpose ResolutionPurpose
	resolver := PurposeAwareExecutorResolverFunc(func(_ context.Context, request ResolutionRequest) (Executor, error) {
		purpose = request.Purpose
		return nil, nil
	})
	if _, err := resolver.Resolve(context.Background(), validResolutionSnapshot()); err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if purpose != ResolutionSubmit {
		t.Fatalf("legacy resolution purpose = %q, want %q", purpose, ResolutionSubmit)
	}
}

func validResolutionSnapshot() ExecutionSnapshot {
	return ExecutionSnapshot{
		TenantID:               "tenant_1",
		JobID:                  "job_1",
		AttemptID:              "attempt_1",
		Protocol:               "OPENAI",
		ChannelID:              "channel_1",
		CredentialID:           "credential_1",
		UpstreamModelID:        "image-model",
		AdapterRevision:        "openai/v1",
		ProviderIdempotencyKey: "m2a-attempt-attempt_1",
		Request: media.Request{
			RequestID:     "request_1",
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-model",
			Prompt:        "draw",
			Output:        media.OutputOptions{Count: 1},
		},
	}
}
