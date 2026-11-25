package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func PreviewImageRequest(request media.Request, model string) (json.RawMessage, error) {
	return previewImageRequest(request, model, "OPENAI", AdapterRevision)
}

func PreviewMedia2APIImageRequest(request media.Request, model string) (json.RawMessage, error) {
	return previewImageRequest(request, model, "MEDIA2API", Media2APIAdapterRevision)
}

func previewImageRequest(request media.Request, model, protocol, revision string) (json.RawMessage, error) {
	projected, err := request.ProjectImageProtocol(protocol, model)
	if err != nil {
		return nil, err
	}
	if request.ImageContract == nil {
		return nil, fmt.Errorf("preview requires an intermediate image request")
	}
	snapshot := provider.ExecutionSnapshot{Protocol: protocol, AdapterRevision: revision, UpstreamModelID: model, Request: projected}
	if err := previewassets.Validate(request); err != nil {
		return nil, err
	}
	executor := &Executor{protocol: protocol, baseURL: "https://preview.invalid/v1", inputResolver: previewassets.Resolver{}, maxInputBytes: 1 << 20}
	if decision := executor.PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
		return nil, fmt.Errorf("%s: %s", decision.Issue.Param, decision.Issue.Message)
	}
	// Choose the same edit transport as Submit and expose actual multipart parts.
	if projected.Operation == media.OperationEdit {
		if protocol == "MEDIA2API" || len(nativeOptions(snapshot.Request).Images) > 0 {
			encoded, err := executor.jsonEditRequest(context.Background(), snapshot)
			if err != nil {
				return nil, err
			}
			return io.ReadAll(encoded.Body)
		}
		encoded, err := executor.multipartRequest(context.Background(), snapshot, "/images/edits")
		if err != nil {
			return nil, err
		}
		return previewMultipart(encoded)
	}
	encoded, err := executor.generationRequest(snapshot)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(encoded.Body)
}

// Multipart is represented as ordered form parts, not as a fictitious JSON API.
func previewMultipart(request httpx.Request) (json.RawMessage, error) {
	_, params, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil {
		return nil, err
	}
	reader := multipart.NewReader(request.Body, params["boundary"])
	parts := []any{}
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(part)
		_ = part.Close()
		if err != nil {
			return nil, err
		}
		value := map[string]any{"name": part.FormName()}
		if part.FileName() != "" {
			value["filename"] = part.FileName()
			value["base64"] = base64.StdEncoding.EncodeToString(data)
		} else {
			value["value"] = string(data)
		}
		parts = append(parts, value)
	}
	return json.Marshal(map[string]any{"encoding": "multipart/form-data", "parts": parts})
}

// PreviewImageResponse decodes a completed JSON response through the production
// parser without a client, credentials, or an upstream request.
func PreviewImageResponse(raw []byte, protocol string, maxBytes int64) (*provider.Completion, error) {
	if protocol != "OPENAI" && protocol != "MEDIA2API" {
		return nil, fmt.Errorf("unsupported image response protocol")
	}
	response, err := decodeImageResponse(raw)
	if err != nil {
		return nil, err
	}
	if response.Error != nil || isFailedStatus(response.Status) {
		return nil, fmt.Errorf("provider response is failed")
	}
	if strings.TrimSpace(response.Status) != "" && isPendingStatus(response.Status) {
		return nil, fmt.Errorf("preview requires a completed image response")
	}
	return (&Executor{protocol: protocol, maxOutputBytes: maxBytes}).completion(response, provider.ExecutionSnapshot{})
}
