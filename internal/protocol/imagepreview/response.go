package imagepreview

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
	geminiin "github.com/yukkcat/media2api/internal/protocol/inbound/gemini"
	jsonimagein "github.com/yukkcat/media2api/internal/protocol/inbound/jsonimage"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	"github.com/yukkcat/media2api/internal/protocol/inbound/platformimage"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	"github.com/yukkcat/media2api/internal/provider"
	geminiout "github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
	openaiout "github.com/yukkcat/media2api/internal/provider/openai"
	customout "github.com/yukkcat/media2api/internal/provider/template"
)

const maxPreviewOutputs = 32

// convertResponse previews completed JSON responses only. Output sources are
// matched to fixed samples before becoming ephemeral host artifacts: arbitrary
// provider URLs are never followed and supplied image bytes are never stored.
func convertResponse(input Input, output Output) Output {
	fail := func(stage string, err error) Output {
		output.Issue = &Issue{Stage: stage, Message: err.Error()}
		return output
	}
	if len(input.Request) != 0 || len(input.ImageRules) != 0 || input.ClientOperation != "" {
		return fail("input", fmt.Errorf("response preview does not accept request, image_rules, or client_operation"))
	}
	if _, err := decodeObject(input.ProviderResponse, "provider_response"); err != nil {
		return fail("input", err)
	}
	completion, err := decodeResponse(input)
	if err != nil {
		return fail("response_decode", err)
	}
	if completion == nil {
		return fail("response_decode", fmt.Errorf("provider response contains no completion"))
	}
	defer func() {
		for _, source := range completion.Outputs {
			if source.Inline != nil {
				_ = source.Inline.Close()
			}
		}
	}()
	if err := completion.Validate(); err != nil {
		return fail("response_decode", err)
	}
	result, artifacts, err := sampleResult(completion)
	if err != nil {
		return fail("response_decode", err)
	}
	result.ImageContract, err = result.NormalizeImageResult(completion.ImageExtensions...)
	if err != nil {
		return fail("response_decode", err)
	}
	output.SimulatedAssets = len(artifacts) != 0
	output.ImageResult, err = marshalPreviewDocument(result.ImageContract)
	if err != nil {
		return fail("response_decode", err)
	}
	// The synthetic snapshot supplies deterministic rendering context only. No
	// Job is created, accepted, polled, or persisted by this package.
	created := time.Unix(1700000000, 0).UTC()
	current := jobcontrol.Job{Snapshot: intake.JobSnapshot{ID: "preview", Status: job.StatusSucceeded, CreatedAt: created, CompletedAt: created, CanonicalRequest: media.Request{Kind: media.KindImage, PublicModelID: input.PublicModel}}, Result: &result}
	rendered, err := renderResponse(input, current, artifacts)
	if err != nil {
		return fail("response_encode", err)
	}
	output.ClientResponse, err = marshalPreviewDocument(rendered)
	if err != nil {
		return fail("response_encode", err)
	}
	output.Compatible = true
	return output
}

func decodeResponse(input Input) (*provider.Completion, error) {
	switch input.ProviderProtocol {
	case "OPENAI", "MEDIA2API":
		return openaiout.PreviewImageResponse(input.ProviderResponse, input.ProviderProtocol, MaxDocumentBytes)
	case "GEMINI":
		return geminiout.PreviewImageResponse(input.ProviderResponse, MaxDocumentBytes)
	case "CUSTOM":
		compiled, err := customout.CompileJSON(input.ProviderTemplate)
		if err != nil {
			return nil, err
		}
		return compiled.PreviewImageResponse(input.ProviderResponse, MaxDocumentBytes)
	default:
		if vendor, ok := jsonimage.FromProtocol(input.ProviderProtocol); ok {
			return vendor.PreviewImageResponse(input.ProviderResponse, MaxDocumentBytes)
		}
		return nil, fmt.Errorf("unsupported provider response protocol")
	}
}

func sampleResult(completion *provider.Completion) (media.Result, []jobcontrol.Artifact, error) {
	result := media.Result{RevisedPrompt: completion.RevisedPrompt, ProviderRequestID: completion.ProviderRequestID, Usage: completion.Usage, TokenUsage: media.CloneTokenUsage(completion.TokenUsage), UsageMeasurements: completion.UsageMeasurements, Warnings: completion.Warnings, NativeResponse: completion.NativeResponse.Clone()}
	if len(completion.Outputs) > maxPreviewOutputs {
		return result, nil, fmt.Errorf("preview supports at most %d image outputs", maxPreviewOutputs)
	}
	var artifacts []jobcontrol.Artifact
	remaining := int64(MaxDocumentBytes)
	for index, source := range completion.Outputs {
		var data []byte
		var ref media.ArtifactReference
		var err error
		switch source.Kind {
		case provider.OutputSourceInline:
			data, err = io.ReadAll(io.LimitReader(source.Inline, remaining+1))
			if err == nil && int64(len(data)) <= remaining {
				ref, err = previewassets.Match(data, source.MediaType)
			} else if err == nil {
				err = fmt.Errorf("preview image outputs exceed 64 KiB")
			}
		case provider.OutputSourceRemoteURL:
			for _, sample := range previewassets.Samples() {
				candidate := media.ArtifactReference{ArtifactID: sample.ArtifactID, MediaType: sample.MediaType}
				url, _ := (previewassets.Resolver{}).URL(context.Background(), provider.ExecutionSnapshot{}, candidate)
				if source.URL == url && source.MediaType == sample.MediaType {
					ref = candidate
					data, err = base64.StdEncoding.DecodeString(sample.Base64)
					break
				}
			}
			if data == nil && err == nil {
				err = fmt.Errorf("preview accepts only built-in sample URLs at https://preview.invalid/artifacts/preview-image-1.png or preview-image-2.png; external images are never fetched")
			}
		}
		if err != nil {
			return result, nil, fmt.Errorf("output %d: %w", index, err)
		}
		remaining -= int64(len(data))
		id := fmt.Sprintf("preview-output-%d", index+1)
		url, _ := (previewassets.Resolver{}).URL(context.Background(), provider.ExecutionSnapshot{}, ref)
		artifacts = append(artifacts, jobcontrol.Artifact{ID: id, MediaType: ref.MediaType, Width: 1, Height: 1, SizeBytes: int64(len(data)), Bytes: data, URL: url})
		result.Artifacts = append(result.Artifacts, media.ArtifactResult{ArtifactID: id, MediaType: ref.MediaType, Width: 1, Height: 1, SizeBytes: int64(len(data))})
	}
	return result, artifacts, nil
}

func renderResponse(input Input, current jobcontrol.Job, artifacts []jobcontrol.Artifact) (any, error) {
	switch input.ClientProtocol {
	case "OPENAI":
		return openaiin.RenderImageResult(current, artifacts, jobcontrol.ProjectionBase64)
	case "MEDIA2API":
		return platformimage.RenderImageResult(current, artifacts, jobcontrol.ProjectionBase64)
	case "GEMINI":
		return geminiin.RenderImageResult(current, artifacts)
	case "CUSTOM":
		compiled, err := customin.CompileJSON(input.ClientTemplate)
		if err != nil {
			return nil, err
		}
		raw, err := compiled.RenderBounded(customin.PhaseSucceeded, current, artifacts, "preview", MaxDocumentBytes)
		return json.RawMessage(raw), err
	default:
		if vendor, ok := jsonimage.FromProtocol(input.ClientProtocol); ok {
			projection := jobcontrol.ProjectionURL
			if vendor == jsonimage.Imagen || vendor == jsonimage.Stability {
				projection = jobcontrol.ProjectionBase64
			}
			return jsonimagein.Render(vendor, current, artifacts, projection)
		}
		return nil, fmt.Errorf("unsupported client response protocol")
	}
}

func marshalPreviewDocument(value any) (json.RawMessage, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxDocumentBytes {
		return nil, fmt.Errorf("converted preview document exceeds 64 KiB")
	}
	if _, err := decodeObject(raw, "converted preview document"); err != nil {
		return nil, err
	}
	return raw, nil
}
