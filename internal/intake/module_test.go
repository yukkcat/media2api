package intake_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/intake/memory"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/testkit"
)

func TestCreateJobCommitsEachSubmissionAsANewJob(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	command := validCommand("idem-create-0001", "a lighthouse in rain")

	created, err := module.CreateJob(context.Background(), client, command)
	if err != nil {
		t.Fatalf("create Job: %v", err)
	}
	if created.Job.Status != job.StatusQueued {
		t.Fatalf("status = %q, want %q", created.Job.Status, job.StatusQueued)
	}
	if created.Job.Version != 1 {
		t.Fatalf("version = %d, want 1", created.Job.Version)
	}

	if !strings.HasPrefix(created.Job.ID, "job_") || !strings.HasPrefix(created.Job.CanonicalRequest.RequestID, "req_") {
		t.Fatalf("generated IDs = Job %q, Request %q", created.Job.ID, created.Job.CanonicalRequest.RequestID)
	}

	// A repeated body and reused caller key are still a new logical submission.
	secondCommand := validCommand("idem-create-0001", "a lighthouse in rain")
	secondCommand.CanonicalRequest.ProviderOptions = map[string]json.RawMessage{
		"seed": json.RawMessage("{ \"mode\" : \"fixed\", \"value\" : 7 }"),
	}
	secondCommand.Metadata = map[string]string{"second": "b", "first": "a"}
	second, err := module.CreateJob(context.Background(), client, secondCommand)
	if err != nil {
		t.Fatalf("second submission: %v", err)
	}
	if second.Job.ID == created.Job.ID {
		t.Fatalf("second Job reused first Job ID %q", created.Job.ID)
	}
	if second.Job.Status != job.StatusQueued {
		t.Fatalf("second status = %q, want %q", second.Job.Status, job.StatusQueued)
	}

	stats := repository.Stats()
	assertStats(t, stats, memory.Stats{Jobs: 2, Events: 2, Outbox: 2})
}

func TestBeforeAcceptanceRegistersBeforeCommit(t *testing.T) {
	module, repository, client := newFixture(t)
	command := validCommand("live-output", "a cat")
	var registered string
	command.BeforeAcceptance = func(ctx context.Context, tenantID, jobID string) error {
		if tenantID != client.TenantID || jobID == "" || repository.Stats().Jobs != 0 {
			t.Fatal("registration did not precede durable acceptance")
		}
		registered = jobID
		return nil
	}
	created, err := module.CreateJob(context.Background(), client, command)
	if err != nil || created.Job.ID != registered || repository.Stats().Jobs != 1 {
		t.Fatalf("accepted=%+v registered=%q error=%v", created, registered, err)
	}
}

func TestBeforeAcceptanceFailureDoesNotCreateJob(t *testing.T) {
	module, repository, client := newFixture(t)
	command := validCommand("live-output", "a cat")
	failure := errors.New("response channel unavailable")
	command.BeforeAcceptance = func(context.Context, string, string) error { return failure }
	if _, err := module.CreateJob(context.Background(), client, command); !errors.Is(err, failure) {
		t.Fatalf("error = %v", err)
	}
	assertStats(t, repository.Stats(), memory.Stats{})
}

func TestCreateUnifiedAsyncEditBindsVerifiedArtifactMime(t *testing.T) {
	t.Parallel()

	module, _, client := newFixture(t)
	created, err := module.CreateJob(context.Background(), client, intake.CreateCommand{
		SubmissionID:   "idem-unified-edit-0001",
		ClientProtocol: intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"},
		CanonicalRequest: media.Request{
			Kind: media.KindImage, Operation: media.OperationEdit, PublicModelID: "image-pro",
			Prompt: "replace the sky", Inputs: []media.ArtifactReference{{ArtifactID: "art_input_1"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	contract := created.Job.CanonicalRequest.ImageContract
	if contract == nil || len(contract.Assets) != 1 || contract.Assets[0].MediaType != "image/png" || contract.Assets[0].Source.ArtifactID != "art_input_1" {
		t.Fatalf("verified image input did not enter ImageRequest: %+v", contract)
	}
}

func TestCreateJobConcurrentSubmissionsCreateIndependentJobs(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	command := validCommand("idem-concurrent-0001", "a precise concurrency fixture")

	const submissions = 100
	start := make(chan struct{})
	results := make(chan intake.CreateResult, submissions)
	errorsCh := make(chan error, submissions)
	var workers sync.WaitGroup
	workers.Add(submissions)
	for range submissions {
		go func() {
			defer workers.Done()
			<-start
			result, err := module.CreateJob(context.Background(), client, command)
			if err != nil {
				errorsCh <- err
				return
			}
			results <- result
		}()
	}
	close(start)
	workers.Wait()
	close(results)
	close(errorsCh)

	for err := range errorsCh {
		t.Errorf("concurrent CreateJob: %v", err)
	}
	seenIDs := make(map[string]struct{}, submissions)
	created := 0
	seen := 0
	for result := range results {
		seen++
		created++
		if _, exists := seenIDs[result.Job.ID]; exists {
			t.Errorf("Job ID %q was reused", result.Job.ID)
		}
		seenIDs[result.Job.ID] = struct{}{}
	}
	if seen != submissions {
		t.Fatalf("successful submissions = %d, want %d", seen, submissions)
	}
	if created != submissions {
		t.Fatalf("newly created responses = %d, want %d", created, submissions)
	}
	assertStats(t, repository.Stats(), memory.Stats{
		Jobs: submissions, Events: submissions, Outbox: submissions,
	})
}

func TestCreateJobDoesNotReuseJobForRepeatedSubmissionSeed(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	first, err := module.CreateJob(context.Background(), client, validCommand("idem-conflict-0001", "first prompt"))
	if err != nil {
		t.Fatalf("create first Job: %v", err)
	}

	second, err := module.CreateJob(context.Background(), client, validCommand("idem-conflict-0001", "changed prompt"))
	if err != nil || second.Job.ID == first.Job.ID {
		t.Fatalf("repeated submission seed reused a Job: %+v, error = %v", second, err)
	}
	assertStats(t, repository.Stats(), memory.Stats{
		Jobs: 2, Events: 2, Outbox: 2,
	})
}

func TestCreateJobCreatesNewJobWithoutSubmissionSeed(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	first, err := module.CreateJob(context.Background(), client, validCommand("", "first prompt"))
	if err != nil {
		t.Fatalf("create first Job: %v", err)
	}
	second, err := module.CreateJob(context.Background(), client, validCommand("", "second prompt"))
	if err != nil {
		t.Fatalf("create second Job: %v", err)
	}
	if first.Job.ID == second.Job.ID {
		t.Fatalf("empty submission seed reused a Job: first=%+v second=%+v", first, second)
	}
	assertStats(t, repository.Stats(), memory.Stats{Jobs: 2, Events: 2, Outbox: 2})
}

func TestCreateJobAcceptsSameSubmissionSeedAcrossClientAdapterRevisions(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	first := validCommand("idem-client-revision-0001", "same logical payload")
	if _, err := module.CreateJob(context.Background(), client, first); err != nil {
		t.Fatalf("create first Job: %v", err)
	}

	changedRevision := validCommand("idem-client-revision-0001", "same logical payload")
	changedRevision.ClientProtocol.AdapterRevision = "test/v2"
	second, err := module.CreateJob(context.Background(), client, changedRevision)
	if err != nil {
		t.Fatalf("changed adapter revision = %+v, error = %v", second, err)
	}
	assertStats(t, repository.Stats(), memory.Stats{
		Jobs: 2, Events: 2, Outbox: 2,
	})
}

func TestCreateJobConcurrentClientAdapterRevisionsCreateIndependentJobs(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	const submissions = 100
	type outcome struct {
		identity intake.ClientProtocolIdentity
		result   intake.CreateResult
		err      error
	}

	start := make(chan struct{})
	outcomes := make(chan outcome, submissions)
	var workers sync.WaitGroup
	workers.Add(submissions)
	for index := range submissions {
		go func() {
			defer workers.Done()
			command := validCommand("idem-client-revision-race-0001", "same concurrent payload")
			if index%2 != 0 {
				command.ClientProtocol.AdapterRevision = "test/v2"
			}
			<-start
			result, err := module.CreateJob(context.Background(), client, command)
			outcomes <- outcome{identity: command.ClientProtocol, result: result, err: err}
		}()
	}
	close(start)
	workers.Wait()
	close(outcomes)

	created := 0
	succeeded := 0
	conflicted := 0
	for outcome := range outcomes {
		if outcome.err != nil {
			t.Fatalf("CreateJob() error = %v", outcome.err)
		}
		succeeded++
		created++
		if outcome.result.Job.ClientProtocol != outcome.identity {
			t.Fatalf("successful identity = %+v, stored %+v", outcome.identity, outcome.result.Job.ClientProtocol)
		}
	}
	if succeeded != submissions || conflicted != 0 || created != submissions {
		t.Fatalf("outcomes = succeeded:%d conflicted:%d created:%d", succeeded, conflicted, created)
	}
	assertStats(t, repository.Stats(), memory.Stats{
		Jobs: submissions, Events: submissions, Outbox: submissions,
	})
}

func TestCreateJobAdmissionFailuresAreAtomic(t *testing.T) {
	t.Parallel()

	t.Run("same submission seed accepts 1000 pending jobs", func(t *testing.T) {
		module, repository, client := newFixture(t)
		for i := range 1000 {
			if _, err := module.CreateJob(context.Background(), client, validCommand(fmt.Sprintf("idem-unlimited-%04d", i), "image")); err != nil {
				t.Fatalf("create job %d: %v", i, err)
			}
		}
		assertStats(t, repository.Stats(), memory.Stats{Jobs: 1000, Events: 1000, Outbox: 1000})
	})
}

func TestCreateJobRequiresSignedWebhookSecretReference(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		secretRef string
	}{
		{name: "missing", secretRef: ""},
		{name: "whitespace", secretRef: " callback"},
		{name: "unsafe characters", secretRef: "callback.secret"},
		{name: "too long", secretRef: strings.Repeat("a", 129)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			module, repository, client := newFixture(t)
			command := validCommand("idem-webhook-"+strings.NewReplacer(" ", "-", ".", "-").Replace(test.name), "signed callback")
			command.Webhook = &intake.Webhook{URL: "https://callbacks.example.test/media", SecretRef: test.secretRef}

			_, err := module.CreateJob(context.Background(), client, command)
			assertFault(t, err, intake.FaultBadRequest, "invalid_webhook")
			assertStats(t, repository.Stats(), memory.Stats{})
		})
	}
}

func TestCreateJobEnforcesModelRevisionCapabilities(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	command := validCommand("idem-capability-0001", "too many images")
	command.CanonicalRequest.Output.Count = 5

	_, err := module.CreateJob(context.Background(), client, command)
	assertFault(t, err, intake.FaultUnprocessable, "unsupported_model_capability")
	assertStats(t, repository.Stats(), memory.Stats{})
}

func TestCreateJobAllowsProviderOptionsWhenModelAllowlistIsEmpty(t *testing.T) {
	t.Parallel()

	client := intake.AuthenticatedClient{TenantID: "tenant_test", ClientKeyID: "ck_test"}
	revision := intake.ModelRevision{
		ID:                 "mr_image_v1",
		TenantID:           client.TenantID,
		PublicModelID:      "image-pro",
		SchedulingDomainID: "m2a:{img:000}",
		Capabilities: intake.Capabilities{
			MediaKind:  media.KindImage,
			Operations: []media.Operation{media.OperationGenerate},
			MaxOutputs: 1,
		},
		PartialOutputPolicy: "REQUIRE_ALL",
	}
	repository, err := memory.NewAdapter(memory.Config{
		ModelRevisions: []intake.ModelRevision{revision},
		Grants:         []memory.Grant{{TenantID: client.TenantID, ClientKeyID: client.ClientKeyID, PublicModelID: revision.PublicModelID}},
	})
	if err != nil {
		t.Fatalf("new memory Repository: %v", err)
	}
	module, err := intake.NewModule(repository, &testkit.SequenceIDs{}, testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)))
	if err != nil {
		t.Fatalf("new Intake Module: %v", err)
	}
	command := validCommand("idem-provider-option-empty-0001", "a lighthouse in rain")
	command.CanonicalRequest.Output.Count = 1
	command.CanonicalRequest.ProviderOptions = map[string]json.RawMessage{"output_format": json.RawMessage(`"png"`)}
	created, err := module.CreateJob(context.Background(), client, command)
	if err != nil {
		t.Fatalf("CreateJob() error = %v", err)
	}
	if got := string(created.Job.CanonicalRequest.ProviderOptions["output_format"]); got != `"png"` {
		t.Fatalf("stored output_format = %s, want %s", got, `"png"`)
	}
}

func TestCreateJobRejectsVideoEvenWhenModelRevisionDeclaresIt(t *testing.T) {
	t.Parallel()

	client := intake.AuthenticatedClient{TenantID: "tenant_test", ClientKeyID: "ck_test"}
	revision := intake.ModelRevision{
		ID:                 "mr_video_v1",
		TenantID:           client.TenantID,
		PublicModelID:      "video-pro",
		SchedulingDomainID: "m2a:{video:000}",
		Capabilities: intake.Capabilities{
			MediaKind:          media.KindVideo,
			Operations:         []media.Operation{media.OperationGenerate},
			MaxOutputs:         1,
			MaxDurationSeconds: 60,
		},
		PartialOutputPolicy: "REQUIRE_ALL",
	}
	repository, err := memory.NewAdapter(memory.Config{
		ModelRevisions: []intake.ModelRevision{revision},
		Grants: []memory.Grant{{
			TenantID: client.TenantID, ClientKeyID: client.ClientKeyID, PublicModelID: revision.PublicModelID,
		}},
	})
	if err != nil {
		t.Fatalf("new memory Repository: %v", err)
	}
	calls := &intakeRepositoryCalls{Repository: repository}
	module, err := intake.NewModule(
		calls,
		&testkit.SequenceIDs{},
		testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)),
	)
	if err != nil {
		t.Fatalf("new Intake Module: %v", err)
	}

	command := validCommand("idem-video-gated-0001", "generate a short clip")
	command.CanonicalRequest.Kind = media.KindVideo
	command.CanonicalRequest.PublicModelID = revision.PublicModelID
	command.CanonicalRequest.Output.DurationSeconds = 5

	_, err = module.CreateJob(context.Background(), client, command)
	assertFault(t, err, intake.FaultUnprocessable, "unsupported_media_kind")
	assertStats(t, repository.Stats(), memory.Stats{})
	if calls.resolveModelRevision != 0 || calls.resolveInputArtifacts != 0 || calls.commitAcceptance != 0 {
		t.Fatalf("repository calls = %+v, want no repository calls for unsupported video", calls)
	}
}

type intakeRepositoryCalls struct {
	intake.Repository
	resolveModelRevision  int
	resolveInputArtifacts int
	commitAcceptance      int
}

func (calls *intakeRepositoryCalls) ResolveModelRevision(ctx context.Context, client intake.AuthenticatedClient, publicModelID string) (intake.ModelRevision, error) {
	calls.resolveModelRevision++
	return calls.Repository.ResolveModelRevision(ctx, client, publicModelID)
}

func (calls *intakeRepositoryCalls) ResolveInputArtifacts(ctx context.Context, client intake.AuthenticatedClient, inputs []media.ArtifactReference, mask *media.ArtifactReference) (intake.InputResolution, error) {
	calls.resolveInputArtifacts++
	return calls.Repository.ResolveInputArtifacts(ctx, client, inputs, mask)
}

func (calls *intakeRepositoryCalls) CommitAcceptance(ctx context.Context, acceptance intake.Acceptance) (intake.CommitResult, error) {
	calls.commitAcceptance++
	return calls.Repository.CommitAcceptance(ctx, acceptance)
}

func TestCreateJobSelectsInputPreparationBeforeExecution(t *testing.T) {
	t.Parallel()

	module, _, client := newFixture(t)
	command := validCommand("idem-inputs-0001", "edit the supplied image")
	command.CanonicalRequest.Operation = media.OperationEdit
	command.CanonicalRequest.Inputs = []media.ArtifactReference{{ArtifactID: "art_input_1"}}

	result, err := module.CreateJob(context.Background(), client, command)
	if err != nil {
		t.Fatalf("create Job: %v", err)
	}
	if result.Job.Status != job.StatusPreparingInputs {
		t.Fatalf("status = %q, want %q", result.Job.Status, job.StatusPreparingInputs)
	}
}

func TestCreateJobMaterializesURLPreparationDescriptor(t *testing.T) {
	t.Parallel()

	module, repository, client := newFixture(t)
	command := validCommand("idem-url-prep-0001", "edit the remote image")
	command.CanonicalRequest.Operation = media.OperationEdit
	command.CanonicalRequest.Inputs = []media.ArtifactReference{{ArtifactID: "pending_remote_image"}}
	command.InputPreparations = []intake.InputPreparationRequest{{
		PlaceholderArtifactID: "pending_remote_image",
		SourceURL:             "https://cdn.example.test/image.png",
		DeclaredMediaType:     "image/png",
		Role:                  intake.InputPreparationRoleInput,
		Position:              0,
	}}

	result, err := module.CreateJob(context.Background(), client, command)
	if err != nil {
		t.Fatalf("create Job: %v", err)
	}
	if result.Job.Status != job.StatusPreparingInputs {
		t.Fatalf("status = %q, want %q", result.Job.Status, job.StatusPreparingInputs)
	}
	if len(result.Job.CanonicalRequest.Inputs) != 1 {
		t.Fatalf("canonical input count = %d, want 1", len(result.Job.CanonicalRequest.Inputs))
	}
	artifactID := result.Job.CanonicalRequest.Inputs[0].ArtifactID
	if strings.HasPrefix(artifactID, "pending_") || !strings.HasPrefix(artifactID, "art_") {
		t.Fatalf("canonical input Artifact ID = %q, want durable art_ ID", artifactID)
	}
	stored, found := repository.GetInputArtifact(client.TenantID, artifactID)
	if !found || stored.Ready || stored.JobID != result.Job.ID || stored.SourceURL != "https://cdn.example.test/image.png" {
		t.Fatalf("stored preparation = %+v found=%t", stored, found)
	}
}

func TestCreateJobRejectsUnboundInputPreparation(t *testing.T) {
	t.Parallel()

	module, _, client := newFixture(t)
	command := validCommand("idem-url-prep-0002", "unbound")
	command.InputPreparations = []intake.InputPreparationRequest{{
		PlaceholderArtifactID: "pending_unbound",
		SourceURL:             "https://cdn.example.test/image.png",
		Role:                  intake.InputPreparationRoleInput,
		Position:              0,
	}}
	_, err := module.CreateJob(context.Background(), client, command)
	assertFault(t, err, intake.FaultBadRequest, "invalid_input_preparations")
}

func TestCreateJobNormalizesRemoteImageMIMEBeforeAcceptance(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		declared  string
		reference string
		want      string
	}{
		{name: "alias declaration", declared: "image/jpg", want: "image/jpeg"},
		{name: "uppercase parameters", declared: "IMAGE/JPEG; charset=binary", reference: "image/jpg", want: "image/jpeg"},
		{name: "reference declaration", reference: "image/jpg", want: "image/jpeg"},
		{name: "GIF supported", declared: "image/gif", want: "image/gif"},
	} {
		t.Run(test.name, func(t *testing.T) {
			module, repository, client := newFixture(t)
			command := validCommand("remote-source-normalization", "edit image")
			command.CanonicalRequest.Operation = media.OperationEdit
			command.CanonicalRequest.Inputs = []media.ArtifactReference{{ArtifactID: "pending_image", MediaType: test.reference}}
			const source = "https://cdn.example.test/image?signature=a%2Fb%2BC"
			command.InputPreparations = []intake.InputPreparationRequest{{PlaceholderArtifactID: "pending_image", SourceURL: source, DeclaredMediaType: test.declared, Role: intake.InputPreparationRoleInput}}
			result, err := module.CreateJob(context.Background(), client, command)
			if err != nil {
				t.Fatalf("CreateJob() = %v", err)
			}
			reference := result.Job.CanonicalRequest.Inputs[0]
			stored, found := repository.GetInputArtifact(client.TenantID, reference.ArtifactID)
			if !found || reference.MediaType != test.want || stored.DeclaredMediaType != test.want || stored.SourceURL != source {
				t.Fatalf("reference=%+v stored=%+v found=%t", reference, stored, found)
			}
			if command.InputPreparations[0].DeclaredMediaType != test.declared || command.CanonicalRequest.Inputs[0].MediaType != test.reference {
				t.Fatal("normalization mutated the caller's request")
			}
		})
	}
}

func TestCreateJobRejectsUnsupportedRemoteImageBeforePersistence(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		declared  string
		reference string
		source    string
	}{
		{name: "AVIF", declared: "image/avif"},
		{name: "SVG", declared: "image/svg+xml"},
		{name: "unsupported reference", reference: "image/avif"},
		{name: "conflicting MIME", declared: "image/png", reference: "image/jpeg"},
		{name: "invalid HTTPS URL", source: "http://cdn.example.test/image"},
		{name: "invalid port", source: "https://cdn.example.test:65536/image"},
	} {
		t.Run(test.name, func(t *testing.T) {
			module, repository, client := newFixture(t)
			command := validCommand("remote-source-reject", "edit image")
			command.CanonicalRequest.Operation = media.OperationEdit
			command.CanonicalRequest.Inputs = []media.ArtifactReference{{ArtifactID: "pending_image", MediaType: test.reference}}
			source := test.source
			if source == "" {
				source = "https://cdn.example.test/image"
			}
			command.InputPreparations = []intake.InputPreparationRequest{{PlaceholderArtifactID: "pending_image", SourceURL: source, DeclaredMediaType: test.declared, Role: intake.InputPreparationRoleInput}}
			_, err := module.CreateJob(context.Background(), client, command)
			assertFault(t, err, intake.FaultBadRequest, "invalid_input_preparations")
			assertStats(t, repository.Stats(), memory.Stats{})
		})
	}
}

func TestCreateJobNormalizesRemoteMIMEInExistingImageContract(t *testing.T) {
	t.Parallel()
	module, repository, client := newFixture(t)
	command := validCommand("existing-contract-source-normalization", "edit remote image")
	command.ClientProtocol = intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"}
	command.CanonicalRequest.Operation = media.OperationEdit
	command.CanonicalRequest.Inputs = []media.ArtifactReference{{ArtifactID: "pending_image", MediaType: "image/jpg"}}
	if err := command.CanonicalRequest.BindImageContract("UNIFIED_ASYNC"); err != nil || command.CanonicalRequest.ImageContract == nil {
		t.Fatalf("BindImageContract() = %v contract=%+v", err, command.CanonicalRequest.ImageContract)
	}
	command.InputPreparations = []intake.InputPreparationRequest{{PlaceholderArtifactID: "pending_image", SourceURL: "https://cdn.example.test/image", DeclaredMediaType: "IMAGE/JPEG; charset=binary", Role: intake.InputPreparationRoleInput}}
	result, err := module.CreateJob(context.Background(), client, command)
	if err != nil {
		t.Fatalf("CreateJob() = %v", err)
	}
	asset := result.Job.CanonicalRequest.ImageContract.Assets[0]
	reference := result.Job.CanonicalRequest.Inputs[0]
	stored, found := repository.GetInputArtifact(client.TenantID, reference.ArtifactID)
	if !found || asset.MediaType != "image/jpeg" || reference.MediaType != asset.MediaType || stored.DeclaredMediaType != asset.MediaType || asset.Source.ArtifactID != reference.ArtifactID {
		t.Fatalf("asset=%+v reference=%+v stored=%+v", asset, reference, stored)
	}
	if command.CanonicalRequest.ImageContract.Assets[0].MediaType != "image/jpg" || command.CanonicalRequest.ImageContract.Assets[0].Source.ArtifactID != "pending_image" {
		t.Fatal("normalization mutated the caller's image contract")
	}
}

func newFixture(t *testing.T) (*intake.Module, *memory.Adapter, intake.AuthenticatedClient) {
	t.Helper()
	client := intake.AuthenticatedClient{
		TenantID:    "tenant_test",
		ClientKeyID: "ck_test",
	}
	revision := intake.ModelRevision{
		ID:                 "mr_image_v1",
		TenantID:           client.TenantID,
		PublicModelID:      "image-pro",
		SchedulingDomainID: "m2a:{img:000}",
		Capabilities: intake.Capabilities{
			MediaKind:              media.KindImage,
			Operations:             []media.Operation{media.OperationGenerate, media.OperationEdit},
			MaxOutputs:             4,
			MaxInputs:              4,
			MaxWidth:               2048,
			MaxHeight:              2048,
			SupportsMask:           true,
			AllowedAspectRatios:    []string{"1:1", "16:9"},
			AllowedQualities:       []string{"standard", "hd"},
			AllowedProviderOptions: []string{"seed"},
		}, PartialOutputPolicy: "REQUIRE_ALL",
	}
	repository, err := memory.NewAdapter(memory.Config{

		ModelRevisions: []intake.ModelRevision{revision},
		Grants: []memory.Grant{{
			TenantID:      client.TenantID,
			ClientKeyID:   client.ClientKeyID,
			PublicModelID: revision.PublicModelID,
		}},
		InputArtifacts: []memory.InputArtifact{{
			TenantID:   client.TenantID,
			ArtifactID: "art_input_1",
			MediaType:  "image/png",
			Ready:      false,
		}},
	})
	if err != nil {
		t.Fatalf("new memory Repository: %v", err)
	}
	module, err := intake.NewModule(
		repository,
		&testkit.SequenceIDs{},
		testkit.NewManualClock(time.Date(2026, 8, 30, 12, 0, 0, 0, time.UTC)),
	)
	if err != nil {
		t.Fatalf("new Intake Module: %v", err)
	}
	return module, repository, client
}

func validCommand(submissionID, prompt string) intake.CreateCommand {
	return intake.CreateCommand{
		SubmissionID:   submissionID,
		ClientProtocol: intake.ClientProtocolIdentity{Protocol: "TEST", AdapterRevision: "test/v1"},
		CanonicalRequest: media.Request{
			Kind:          media.KindImage,
			Operation:     media.OperationGenerate,
			PublicModelID: "image-pro",
			Prompt:        prompt,
			Output: media.OutputOptions{
				Count:       2,
				AspectRatio: "1:1",
				Quality:     "standard",
			},
			ProviderOptions: map[string]json.RawMessage{
				"seed": json.RawMessage(`{"value":7,"mode":"fixed"}`),
			},
		},
		Delivery: intake.DeliveryURL,
		Metadata: map[string]string{"first": "a", "second": "b"},
	}
}

func assertFault(t *testing.T, err error, kind intake.FaultKind, code string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %s", kind)
	}
	var fault *intake.Fault
	if !errors.As(err, &fault) {
		t.Fatalf("error = %T %v, want *intake.Fault", err, err)
	}
	if fault.Kind != kind || fault.Code != code {
		t.Fatalf("fault = (%s, %s), want (%s, %s)", fault.Kind, fault.Code, kind, code)
	}
}

func assertStats(t *testing.T, got, want memory.Stats) {
	t.Helper()
	if got != want {
		t.Fatalf("Repository stats = %+v, want %+v", got, want)
	}
}
