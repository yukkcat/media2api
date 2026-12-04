package artifact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"strings"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/execution"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

// ExternalOutput identifies a request-local image without placing its URL or
// bytes in completion documents, events or usage data.
type ExternalOutput struct {
	Position  int    `json:"position"`
	ID        string `json:"id"`
	MediaType string `json:"media_type"`
}

// prepareCompletionOutputs uses the transient path only when the request has
// a live delivery channel. A publication error leaves every output managed.
func (processor *Processor) prepareCompletionOutputs(ctx context.Context, plan execution.Plan, completion provider.Completion) (CompletionManifest, []provider.OutputSource, error) {
	full := manifestFromCompletion(plan, completion)
	if processor.config.TransientOutputs == nil || !plan.AllowsDirectImageOutput() {
		return full, completion.Outputs, nil
	}
	// Inline streams consumed for direct delivery must remain readable if the
	// request disconnects and publication falls back to managed storage.
	sources := append([]provider.OutputSource(nil), completion.Outputs...)
	manifest := full
	manifest.OutputMediaTypes = nil
	var managed []provider.OutputSource
	var transient []provider.TransientOutputDescriptor
	targetMIME := plan.Attempt.Route.ProcessingPolicy.Media.OutputMIME()
	effective, err := plan.EffectiveRequest()
	if err != nil {
		return CompletionManifest{}, nil, err
	}
	intent, _ := effective.ImageTargetIntent(plan.Attempt.Route.Protocol)
	nativeFormat := plan.Attempt.Route.ProcessingPolicy.Media.OutputFormatMode == "NATIVE"
	for position, source := range sources {
		url := source.Kind == provider.OutputSourceRemoteURL && plan.AllowsDirectImageURL() && media.ValidDirectImageURL(source.URL)
		inline := source.Kind == provider.OutputSourceInline && plan.AllowsDirectImageBase64()
		if (!url && !inline) || !directImageMIME(source.MediaType) ||
			(targetMIME != "" && targetMIME != source.MediaType) || (!nativeFormat && intent != nil && intent.Output.MediaType != nil && *intent.Output.MediaType != source.MediaType) {
			managed = append(managed, source)
			manifest.OutputMediaTypes = append(manifest.OutputMediaTypes, outputMediaType(plan, source.MediaType))
			continue
		}
		id := ulid.MustParse(plan.Attempt.ID)
		sum := sha256.Sum256([]byte(fmt.Sprintf("external-image:%s:%d", plan.Attempt.ID, position)))
		copy(id[6:], sum[:10])
		descriptor := provider.TransientOutputDescriptor{Position: position, ID: id.String(), MediaType: source.MediaType, URL: source.URL}
		if inline {
			payload, readErr := io.ReadAll(newIntegrityReader(ctx, source.Inline, processor.config.MaxObjectBytes))
			sources[position].Inline = io.NopCloser(io.MultiReader(bytes.NewReader(payload), source.Inline))
			if readErr != nil {
				// Preserve the read failure after the buffered prefix. The ordinary
				// handoff path records the completed provider attempt before failing,
				// so recovery cannot mistake this for an unknown provider outcome.
				sources[position].Inline = io.NopCloser(io.MultiReader(bytes.NewReader(payload), failedOutputReader{readErr}))
				return full, sources, nil
			}
			if int64(len(payload)) > processor.config.MaxObjectBytes {
				return full, sources, nil
			}
			sources[position].Inline = io.NopCloser(bytes.NewReader(payload))
			metadata, validateErr := processor.validator.Validate(ctx, media.KindImage, source.MediaType, bytes.NewReader(payload), int64(len(payload)))
			if validateErr == nil {
				validateErr = metadata.Validate(media.KindImage)
			}
			if validateErr != nil {
				return full, sources, nil
			}
			descriptor.Base64 = base64.StdEncoding.EncodeToString(payload)
		}
		manifest.ExternalOutputs = append(manifest.ExternalOutputs, ExternalOutput{Position: position, ID: descriptor.ID, MediaType: descriptor.MediaType})
		transient = append(transient, descriptor)
	}
	snapshot := provider.ExecutionSnapshot{TenantID: plan.Job.TenantID, JobID: plan.Job.ID, AttemptID: plan.Attempt.ID}
	for _, descriptor := range transient {
		if err := processor.config.TransientOutputs.PublishTransientOutput(ctx, snapshot, descriptor); err != nil {
			return full, sources, nil
		}
	}
	return manifest, managed, nil
}

type failedOutputReader struct{ err error }

func (reader failedOutputReader) Read([]byte) (int, error) { return 0, reader.err }

func (manifest CompletionManifest) validateExternalOutputs() error {
	prev := -1
	for _, v := range manifest.ExternalOutputs {
		if !canonicalULID(v.ID) || !directImageMIME(v.MediaType) || v.Position <= prev || v.Position >= len(manifest.OutputMediaTypes)+len(manifest.ExternalOutputs) {
			return fmt.Errorf("invalid external image output descriptor")
		}
		prev = v.Position
	}
	return nil
}

func directImageMIME(m string) bool {
	canonical, err := CanonicalImageMediaType(m)
	return err == nil && canonical == strings.ToLower(strings.TrimSpace(m))
}

// OrderedResults restores the provider's output order for mixed URL/byte responses.
func (manifest CompletionManifest) OrderedResults(managed []media.ArtifactResult) []media.ArtifactResult {
	if len(manifest.ExternalOutputs) == 0 {
		return managed
	}
	ordered := make([]media.ArtifactResult, 0, len(managed)+len(manifest.ExternalOutputs))
	for m, e := 0, 0; m < len(managed) || e < len(manifest.ExternalOutputs); {
		if e < len(manifest.ExternalOutputs) && manifest.ExternalOutputs[e].Position == len(ordered) {
			v := manifest.ExternalOutputs[e]
			ordered = append(ordered, media.ArtifactResult{External: true, ArtifactID: v.ID, MediaType: v.MediaType})
			e++
		} else {
			ordered = append(ordered, managed[m])
			m++
		}
	}
	return ordered
}
