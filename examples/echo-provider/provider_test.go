package echo

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
	"github.com/yukkcat/media2api/sdk/plugin/conformance"
)

func fixture() conformance.ProviderFixture {
	request := media.Request{
		Kind: media.KindImage, Operation: media.OperationGenerate, PublicModelID: "echo",
		Prompt: "a small test image", Output: media.OutputOptions{Count: 1},
	}
	return conformance.ProviderFixture{
		Plan: plugin.PlanInput{Request: request, UpstreamModelID: "echo-v1", AdapterRevision: "echo/v1"},
		Attempt: plugin.Attempt{JobID: "job-1", AttemptID: "attempt-1", Request: request,
			UpstreamModelID: "echo-v1", ProviderIdempotencyKey: "idem-1"},
	}
}

func TestCompletedProviderConforms(t *testing.T) {
	provider, err := New(ModeCompleted)
	if err != nil {
		t.Fatal(err)
	}
	report, err := conformance.RunProvider(context.Background(), provider, fixture())
	if err != nil {
		t.Fatal(err)
	}
	if report.Submission == nil || report.Submission.Disposition != plugin.SubmissionCompleted {
		t.Fatalf("submission = %+v", report.Submission)
	}
	if report.Submission.Completion == nil {
		t.Fatal("completed submission did not expose output streams")
	}
	closeCompletion(t, report.Submission.Completion)
}

func TestAcceptedProviderConformsWithoutResubmit(t *testing.T) {
	provider, err := New(ModeAccepted)
	if err != nil {
		t.Fatal(err)
	}
	report, err := conformance.RunProvider(context.Background(), provider, fixture())
	if err != nil {
		t.Fatal(err)
	}
	if report.Submission == nil || report.Submission.Disposition != plugin.SubmissionAccepted {
		t.Fatalf("submission = %+v", report.Submission)
	}
	if report.Poll == nil || report.Poll.Disposition != plugin.PollCompleted {
		t.Fatalf("poll = %+v", report.Poll)
	}
	if report.Poll.Completion == nil {
		t.Fatal("accepted poll did not expose output streams")
	}
	closeCompletion(t, report.Poll.Completion)
	if report.Cancellation != nil || report.Reconciliation != nil {
		t.Fatalf("terminal poll triggered an extra lifecycle call: cancellation=%+v reconciliation=%+v", report.Cancellation, report.Reconciliation)
	}
	if _, err := conformance.RunProviderReconciliation(context.Background(), provider, plugin.ReconcileRequest{Remote: report.Submission.Remote}); err != nil {
		t.Fatal(err)
	}
}

// TestArtifactProviderConformsWithHost exercises the optional Host seam that
// the runtime bridge uses in production. The host fixture deliberately owns
// the returned readers; the Provider only supplies bytes and metadata.
func TestArtifactProviderConformsWithHost(t *testing.T) {
	for _, mode := range []Mode{ModeCompleted, ModeAccepted} {
		t.Run(string(mode), func(t *testing.T) {
			provider, err := New(mode)
			if err != nil {
				t.Fatal(err)
			}
			if err := conformance.ValidateManifest(provider.Manifest(), plugin.PluginKindProvider); err != nil {
				t.Fatal(err)
			}
			host := &recordingArtifactHost{}
			fixture := fixture()
			var completion *plugin.Completion
			if mode == ModeCompleted {
				submission := provider.SubmitWithHost(context.Background(), fixture.Attempt, host)
				if err := submission.Validate(); err != nil {
					t.Fatalf("host submission invalid: %v", err)
				}
				if submission.Disposition != plugin.SubmissionCompleted || submission.Completion == nil {
					t.Fatalf("host submission = %+v", submission)
				}
				completion = submission.Completion
			} else {
				submission := provider.SubmitWithHost(context.Background(), fixture.Attempt, host)
				if err := submission.Validate(); err != nil {
					t.Fatalf("host accepted submission invalid: %v", err)
				}
				if submission.Disposition != plugin.SubmissionAccepted || submission.Remote == nil {
					t.Fatalf("host accepted submission = %+v", submission)
				}
				poll := provider.PollWithHost(context.Background(), *submission.Remote, host)
				if err := poll.Validate(); err != nil {
					t.Fatalf("host poll invalid: %v", err)
				}
				if poll.Disposition != plugin.PollCompleted || poll.Completion == nil {
					t.Fatalf("host poll = %+v", poll)
				}
				completion = poll.Completion
			}
			if completion == nil || len(completion.Outputs) != fixture.Attempt.Request.Output.Count {
				t.Fatalf("host completion = %+v", completion)
			}
			if err := completion.Validate(); err != nil {
				t.Fatalf("host completion invalid: %v", err)
			}
			for index, output := range completion.Outputs {
				payload, err := io.ReadAll(output.Reader)
				if err != nil {
					t.Fatalf("read output %d: %v", index, err)
				}
				if !bytes.Equal(payload, echoPNG()) {
					t.Fatalf("output %d payload differs from deterministic PNG", index)
				}
				if err := output.Reader.Close(); err != nil {
					t.Fatalf("close output %d: %v", index, err)
				}
			}
			if host.writes != fixture.Attempt.Request.Output.Count {
				t.Fatalf("host writes = %d, want %d", host.writes, fixture.Attempt.Request.Output.Count)
			}
		})
	}
}

func TestArtifactProviderReconcileWithHostUsesRemoteEvidence(t *testing.T) {
	provider, err := New(ModeAccepted)
	if err != nil {
		t.Fatal(err)
	}
	host := &recordingArtifactHost{}
	fixture := fixture()
	remote := plugin.RemoteOperation{ID: "echo-remote-attempt-1-n2", ProviderRequestID: fixture.Attempt.ProviderIdempotencyKey}
	result := provider.ReconcileWithHost(context.Background(), plugin.ReconcileRequest{Remote: &remote}, host)
	if err := result.Validate(); err != nil {
		t.Fatalf("reconciliation invalid: %v", err)
	}
	if result.Disposition != plugin.ReconciliationCompleted || result.Completion == nil || result.Remote == nil {
		t.Fatalf("reconciliation = %+v", result)
	}
	if len(result.Completion.Outputs) != 2 || host.writes != 2 {
		t.Fatalf("reconciliation outputs/writes = %d/%d", len(result.Completion.Outputs), host.writes)
	}
	closeCompletion(t, result.Completion)
}

func TestRemoteOutputCountBoundsDurableEvidence(t *testing.T) {
	for _, test := range []struct {
		name string
		id   string
		want int
	}{
		{name: "valid count", id: "echo-remote-attempt-1-n4", want: 4},
		{name: "zero count", id: "echo-remote-attempt-1-n0", want: 1},
		{name: "negative count", id: "echo-remote-attempt-1-n-1", want: 1},
		{name: "oversized count", id: "echo-remote-attempt-1-n999999999", want: 1},
		{name: "malformed count", id: "echo-remote-attempt-1-nnot-a-number", want: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := remoteOutputCount(plugin.RemoteOperation{ID: test.id}); got != test.want {
				t.Fatalf("remoteOutputCount(%q) = %d, want %d", test.id, got, test.want)
			}
		})
	}
}

func TestArtifactProviderPreservesLiabilityWhenHostWriteFails(t *testing.T) {
	provider, err := New(ModeCompleted)
	if err != nil {
		t.Fatal(err)
	}
	host := &recordingArtifactHost{writeErr: errors.New("staging unavailable")}
	result := provider.SubmitWithHost(context.Background(), fixture().Attempt, host)
	if result.Disposition != plugin.SubmissionAmbiguous || result.Failure == nil {
		t.Fatalf("failed host submission = %+v", result)
	}
	if result.Failure.Liability != plugin.LiabilityConfirmed || result.Failure.Retry != plugin.RetryReconcile || result.Failure.Stage != plugin.ExchangeResponseCompleted {
		t.Fatalf("failure evidence = %+v", result.Failure)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("failure result invalid: %v", err)
	}
}

func TestArtifactProviderRejectsMissingHostBeforeExchange(t *testing.T) {
	provider, err := New(ModeCompleted)
	if err != nil {
		t.Fatal(err)
	}
	result := provider.SubmitWithHost(context.Background(), fixture().Attempt, nil)
	if result.Disposition != plugin.SubmissionNotSent || result.Failure == nil {
		t.Fatalf("missing host result = %+v", result)
	}
	if result.Failure.Liability != plugin.LiabilityNone || result.Failure.Stage != plugin.ExchangeBeforeRequestWrite {
		t.Fatalf("missing host evidence = %+v", result.Failure)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("missing host result invalid: %v", err)
	}
}

func closeCompletion(t *testing.T, completion *plugin.Completion) {
	t.Helper()
	if completion == nil {
		return
	}
	for index := range completion.Outputs {
		if completion.Outputs[index].Reader != nil {
			_ = completion.Outputs[index].Reader.Close()
		}
	}
}

type recordingArtifactHost struct {
	writes   int
	writeErr error
}

func (host *recordingArtifactHost) OpenInput(context.Context, media.ArtifactRef) (plugin.ArtifactInput, error) {
	return plugin.ArtifactInput{}, errors.New("echo fixture has no input Artifacts")
}

func (host *recordingArtifactHost) WriteOutput(ctx context.Context, spec plugin.ArtifactOutputSpec, source io.Reader) (plugin.ArtifactOutput, error) {
	if err := ctx.Err(); err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if host.writeErr != nil {
		return plugin.ArtifactOutput{}, host.writeErr
	}
	if err := spec.Validate(); err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if source == nil {
		return plugin.ArtifactOutput{}, errors.New("output source is nil")
	}
	payload, err := io.ReadAll(source)
	if err != nil {
		return plugin.ArtifactOutput{}, err
	}
	if len(payload) == 0 {
		return plugin.ArtifactOutput{}, errors.New("output source is empty")
	}
	host.writes++
	return plugin.ArtifactOutput{
		MediaType: spec.MediaType,
		Reader:    io.NopCloser(bytes.NewReader(payload)),
		SizeBytes: int64(len(payload)),
	}, nil
}

var _ plugin.ArtifactHost = (*recordingArtifactHost)(nil)

func TestManifestIsPublicAndExact(t *testing.T) {
	provider, err := New(ModeCompleted)
	if err != nil {
		t.Fatal(err)
	}
	if err := conformance.ValidateManifest(provider.Manifest(), plugin.PluginKindProvider); err != nil {
		t.Fatal(err)
	}
}
