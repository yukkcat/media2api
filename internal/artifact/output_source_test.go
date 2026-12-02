package artifact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/jpeg"
	"image/png"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

type remoteOutputReaderFunc func(context.Context, string) (artifactfetch.Result, error)

func (reader remoteOutputReaderFunc) Open(ctx context.Context, link string) (artifactfetch.Result, error) {
	return reader(ctx, link)
}

type trackedOutputBody struct {
	io.Reader
	closed bool
}

type trackedOutputStagingStore struct {
	StagingStore
	puts int
}

type uncheckedOutputPutStore struct {
	StagingStore
	partial bool
}

type adoptingOutputPutStore struct {
	StagingStore
	afterPut func(context.Context, StoredObject) error
}

func (store *adoptingOutputPutStore) Put(ctx context.Context, request PutRequest) (StoredObject, error) {
	content, _ := io.ReadAll(request.Body)
	stored, err := store.StagingStore.Put(ctx, PutRequest{Key: request.Key, Body: bytes.NewReader(content), MaxBytes: request.MaxBytes})
	if err != nil {
		return StoredObject{}, err
	}
	if store.afterPut != nil {
		if err := store.afterPut(ctx, stored); err != nil {
			return StoredObject{}, err
		}
	}
	return stored, nil
}

func (store *uncheckedOutputPutStore) Put(ctx context.Context, request PutRequest) (StoredObject, error) {
	var content []byte
	if store.partial {
		buffer := make([]byte, 512)
		count, _ := request.Body.Read(buffer)
		content = buffer[:count]
	} else {
		content, _ = io.ReadAll(request.Body) // Deliberately ignore a late stream error.
	}
	return store.StagingStore.Put(ctx, PutRequest{
		Key: request.Key, Body: bytes.NewReader(content), MaxBytes: request.MaxBytes,
	})
}

type outputTerminalErrorReader struct {
	content []byte
	err     error
}

func (reader *outputTerminalErrorReader) Read(buffer []byte) (int, error) {
	if len(reader.content) == 0 {
		return 0, reader.err
	}
	count := copy(buffer, reader.content)
	reader.content = reader.content[count:]
	return count, nil
}

func (store *trackedOutputStagingStore) Put(ctx context.Context, request PutRequest) (StoredObject, error) {
	store.puts++
	return store.StagingStore.Put(ctx, request)
}

func (body *trackedOutputBody) Close() error {
	body.closed = true
	return nil
}

func unknownRemoteCompletion() provider.Completion {
	return provider.Completion{Outputs: []provider.OutputSource{{
		Kind: provider.OutputSourceRemoteURL, MediaType: UnresolvedImageMediaType,
		URL: "https://cdn.example.test/opaque-result?signature=private-value",
	}}}
}

func TestRemoteOutputUsesVerifiedMIMEAfterDurableHandoff(t *testing.T) {
	for _, responseMIME := range []string{"image/png", ""} {
		t.Run("response="+responseMIME, func(t *testing.T) {
			processor, repository, store := newProcessorFixture(t)
			content := processorTestPNG(t, 7, 4)
			reads := 0
			body := &trackedOutputBody{Reader: &handoffTrackingReader{reader: bytes.NewReader(content), onRead: func() {
				reads++
				if !repository.hasDurableHandoff() {
					t.Error("remote body was read before the durable handoff")
				}
			}}}
			processor.remote = remoteOutputReaderFunc(func(_ context.Context, link string) (artifactfetch.Result, error) {
				if !repository.hasDurableHandoff() || repository.handoff.Manifest.OutputMediaTypes[0] != UnresolvedImageMediaType || repository.artifacts[0].MediaType != UnresolvedImageMediaType {
					t.Fatal("opaque source was opened before its unresolved reservation was durable")
				}
				if link != unknownRemoteCompletion().Outputs[0].URL {
					t.Fatal("source URL changed")
				}
				length := int64(len(content))
				if responseMIME == "" {
					length = -1
				}
				return artifactfetch.Result{Body: body, MediaType: responseMIME, ContentLength: length}, nil
			})
			got, err := processor.Process(t.Context(), validCompletionPlan(), unknownRemoteCompletion())
			if err != nil {
				t.Fatal(err)
			}
			if reads == 0 || !body.closed || len(got.Result.Artifacts) != 1 {
				t.Fatal("remote source was not consumed and closed")
			}
			output := got.Result.Artifacts[0]
			if output.MediaType != "image/png" || output.Width != 7 || output.Height != 4 || output.SizeBytes != int64(len(content)) || output.External {
				t.Fatalf("output metadata was not verified: %+v", output)
			}
			if repository.handoff.Manifest.OutputMediaTypes[0] != "image/png" || repository.artifacts[0].MediaType != "image/png" || repository.handoff.Outputs[0].Evidence.Metadata.MediaType != "image/png" || len(store.objects) != 1 {
				t.Fatal("verified MIME was not propagated through the handoff and artifact")
			}
			durable, err := json.Marshal(repository.handoff)
			if err != nil || bytes.Contains(durable, []byte("private-value")) || bytes.Contains(durable, []byte(UnresolvedImageMediaType)) {
				t.Fatal("completion retained a source secret or unresolved MIME")
			}
		})
	}
}

func TestRemoteOutputRejectsConflictingResponseEvidence(t *testing.T) {
	content := processorTestPNG(t, 3, 2)
	decoded, err := png.Decode(bytes.NewReader(content))
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, decoded, nil); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, providerMIME, responseMIME string
		content                          []byte
		length                           int64
		want                             error
	}{
		{name: "provider versus response", providerMIME: "image/jpeg", responseMIME: "image/png", content: content, length: int64(len(content))},
		{name: "response versus bytes", providerMIME: UnresolvedImageMediaType, responseMIME: "image/png", content: encoded.Bytes(), length: int64(encoded.Len())},
		{name: "provider versus bytes without MIME", providerMIME: "image/jpeg", content: content, length: int64(len(content))},
		{name: "short content length", providerMIME: UnresolvedImageMediaType, responseMIME: "image/png", content: content, length: int64(len(content) - 1), want: artifactfetch.ErrContentLength},
		{name: "long content length", providerMIME: UnresolvedImageMediaType, responseMIME: "image/png", content: content, length: int64(len(content) + 1), want: artifactfetch.ErrContentLength},
		{name: "invalid content length", providerMIME: UnresolvedImageMediaType, responseMIME: "image/png", content: content, length: -2, want: artifactfetch.ErrContentLength},
		{name: "zero content length", providerMIME: UnresolvedImageMediaType, responseMIME: "image/png", content: content, length: 0, want: artifactfetch.ErrEmptyResponse},
		{name: "oversized content length", providerMIME: UnresolvedImageMediaType, responseMIME: "image/png", content: content, length: 1<<20 + 1, want: artifactfetch.ErrResponseTooLarge},
		{name: "unsupported response MIME", providerMIME: UnresolvedImageMediaType, responseMIME: "text/html", content: content, length: int64(len(content))},
	} {
		t.Run(test.name, func(t *testing.T) {
			processor, repository, store := newProcessorFixture(t)
			trackedStore := &trackedOutputStagingStore{StagingStore: store}
			processor.store = trackedStore
			body := &trackedOutputBody{Reader: bytes.NewReader(test.content)}
			processor.remote = remoteOutputReaderFunc(func(context.Context, string) (artifactfetch.Result, error) {
				return artifactfetch.Result{Body: body, MediaType: test.responseMIME, ContentLength: test.length}, nil
			})
			completion := unknownRemoteCompletion()
			completion.Outputs[0].MediaType = test.providerMIME
			_, err := processor.Process(t.Context(), validCompletionPlan(), completion)
			if err == nil || (test.want != nil && !errors.Is(err, test.want)) {
				t.Fatalf("Process() = %v, want rejection %v", err, test.want)
			}
			if !body.closed || len(store.objects) != 0 || repository.handoff.Outputs[0].Evidence != nil || repository.artifacts[0].Status != ContentReserved {
				t.Fatal("invalid source left an open body, published object, or trusted evidence")
			}
			if test.name == "response versus bytes" && trackedStore.puts != 0 {
				t.Fatal("HTTP MIME mismatch reached recoverable staging before validation")
			}
		})
	}
}

func TestRemoteOutputVerifiesTheCompleteStreamBeforeTrustingStaging(t *testing.T) {
	for _, test := range []struct {
		name    string
		partial bool
	}{
		{name: "store stopped early", partial: true},
		{name: "store ignored stream error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			processor, repository, store := newProcessorFixture(t)
			bytesErr := errors.New("upstream stream interrupted")
			content := append(processorTestPNG(t, 4, 3), bytes.Repeat([]byte{0}, 512)...)
			body := &trackedOutputBody{Reader: &outputTerminalErrorReader{content: content, err: bytesErr}}
			processor.remote = remoteOutputReaderFunc(func(context.Context, string) (artifactfetch.Result, error) {
				return artifactfetch.Result{Body: body, MediaType: "image/png", ContentLength: -1}, nil
			})
			processor.store = &uncheckedOutputPutStore{StagingStore: store, partial: test.partial}

			_, err := processor.Process(t.Context(), validCompletionPlan(), unknownRemoteCompletion())
			if err == nil || test.partial && !errors.Is(err, artifactfetch.ErrContentLength) || !test.partial && !errors.Is(err, bytesErr) {
				t.Fatalf("Process() error = %v; partial=%v", err, test.partial)
			}
			if !body.closed || repository.handoff.Outputs[0].Evidence != nil || repository.artifacts[0].Status != ContentReserved {
				t.Fatal("incomplete remote stream left trusted or recoverable staging evidence")
			}
		})
	}
}

func TestSourceVerificationFailureDoesNotDeleteAdoptedStagingObject(t *testing.T) {
	processor, repository, store := newProcessorFixture(t)
	content := append(processorTestPNG(t, 4, 3), bytes.Repeat([]byte{0}, 1024)...)
	processor.store = &adoptingOutputPutStore{StagingStore: store, afterPut: func(ctx context.Context, stored StoredObject) error {
		staged, err := processor.inspectStagingObject(ctx, media.KindImage, "image/png", stored.Key, 0)
		if err != nil {
			return err
		}
		repository.handoffMu.Lock()
		handoff := cloneMemoryHandoff(*repository.handoff)
		repository.handoffMu.Unlock()
		_, err = repository.RecordCompletionHandoffOutput(ctx, RecordCompletionHandoffOutputRequest{
			Plan: handoff.Plan, Position: 0, Evidence: staged, ExpectedVersion: handoff.Version, Now: time.Now().UTC(),
		})
		return err
	}}
	readErr := errors.New("upstream stream interrupted after image bytes")
	processor.remote = remoteOutputReaderFunc(func(context.Context, string) (artifactfetch.Result, error) {
		return artifactfetch.Result{
			Body: &trackedOutputBody{Reader: &outputTerminalErrorReader{content: content, err: readErr}}, MediaType: "image/png", ContentLength: -1,
		}, nil
	})

	_, err := processor.Process(t.Context(), validCompletionPlan(), unknownRemoteCompletion())
	if !errors.Is(err, readErr) {
		t.Fatalf("Process() error = %v, want source read verification failure", err)
	}
	if repository.handoff.Outputs[0].Evidence == nil {
		t.Fatal("concurrent evidence adoption was not recorded")
	}
	if _, err := store.Open(t.Context(), repository.handoff.Outputs[0].StagingObjectKey); err != nil {
		t.Fatalf("source verification failure deleted the adopted staging object: %v", err)
	}
}

func TestRemoteOutputUnknownSourceConvertsInArtifactPipeline(t *testing.T) {
	processor, repository, _ := newProcessorFixture(t)
	content := processorTestPNG(t, 7, 4)
	processor.remote = &imageFixtureFetcher{content: content}
	plan := validCompletionPlan()
	plan.Attempt.Route.ProcessingPolicy.Media.OutputFormat = "JPEG"
	got, err := processor.Process(t.Context(), plan, unknownRemoteCompletion())
	if err != nil {
		t.Fatal(err)
	}
	if got.Result.Artifacts[0].MediaType != "image/jpeg" || repository.handoff.Manifest.OutputMediaTypes[0] != "image/jpeg" || repository.handoff.Outputs[0].Evidence.Metadata.MediaType != "image/jpeg" {
		t.Fatal("conversion did not produce one consistent verified target MIME")
	}
}

func TestRemoteOutputCanonicalizesDeclarationsBeforeReservation(t *testing.T) {
	processor, repository, _ := newProcessorFixture(t)
	processor.remote = &imageFixtureFetcher{content: processorTestPNG(t, 4, 3)}
	completion := unknownRemoteCompletion()
	completion.Outputs[0].MediaType = "IMAGE/PNG; profile=standard"
	got, err := processor.Process(t.Context(), validCompletionPlan(), completion)
	if err != nil {
		t.Fatal(err)
	}
	if got.Result.Artifacts[0].MediaType != "image/png" || repository.handoff.Manifest.OutputMediaTypes[0] != "image/png" || repository.artifacts[0].MediaType != "image/png" {
		t.Fatal("declaration normalization differs between reservation and verification")
	}
}

func TestRemoteOutputUnknownMIMERecoversFromStagingWithoutProvider(t *testing.T) {
	processor, repository, _ := newProcessorFixture(t)
	processor.remote = &imageFixtureFetcher{content: processorTestPNG(t, 6, 5)}
	repository.failRecord = true
	if _, err := processor.Process(t.Context(), validCompletionPlan(), unknownRemoteCompletion()); err == nil {
		t.Fatal("injected evidence write failure was ignored")
	}
	if repository.handoff.Outputs[0].Evidence != nil || repository.handoff.Manifest.OutputMediaTypes[0] != UnresolvedImageMediaType || repository.artifacts[0].MediaType != UnresolvedImageMediaType {
		t.Fatal("unrecorded evidence prematurely changed the reservation MIME")
	}
	processor.remote = nil
	got, err := transferAtRecoveryBoundary(t, t.Context(), processor, repository, cloneExecutionPlan(repository.plan))
	if err != nil {
		t.Fatal(err)
	}
	if got.Result.Artifacts[0].MediaType != "image/png" || repository.handoff.Manifest.OutputMediaTypes[0] != "image/png" || repository.artifacts[0].MediaType != "image/png" {
		t.Fatal("staging recovery did not resolve the provisional MIME")
	}
}

func TestRemoteOutputSourceReplayAfterMIMEResolution(t *testing.T) {
	processor, repository, _ := newProcessorFixture(t)
	fetcher := &imageFixtureFetcher{content: processorTestPNG(t, 6, 5)}
	processor.remote = fetcher
	plan := validCompletionPlan()
	first, err := processor.Process(t.Context(), plan, unknownRemoteCompletion())
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := processor.Process(t.Context(), plan, unknownRemoteCompletion())
	if err != nil {
		t.Fatalf("original unresolved source did not match its verified durable handoff: %v", err)
	}
	if fetcher.calls != 1 || repository.beginCount != 1 || replayed.Result.Artifacts[0].ArtifactID != first.Result.Artifacts[0].ArtifactID {
		t.Fatal("source replay fetched or reserved another artifact")
	}
	changed := unknownRemoteCompletion()
	changed.Outputs[0].MediaType = "image/jpeg"
	if _, err := processor.Process(t.Context(), plan, changed); !errors.Is(err, ErrCompletionAlreadyBegun) {
		t.Fatalf("known MIME mismatch was accepted: %v", err)
	}
}

func TestCompletionManifestMatchesOnlyUnresolvedSourceMIME(t *testing.T) {
	verified := CompletionManifest{OutputMediaTypes: []string{"image/png"}, ProviderRequestID: "request-one"}
	source := verified.Clone()
	source.OutputMediaTypes[0] = UnresolvedImageMediaType
	if !verified.MatchesSource(source) || source.MatchesSource(verified) {
		t.Fatal("source match did not require the unresolved-to-verified direction")
	}
	source.ProviderRequestID = "request-two"
	if verified.MatchesSource(source) {
		t.Fatal("source match ignored changed provider evidence")
	}
	if strings.Contains(verified.OutputMediaTypes[0], "unknown") {
		t.Fatal("source comparison mutated the stored manifest")
	}
}
