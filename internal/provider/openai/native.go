package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

// Only references, scalar flags, and Artifact positions cross the durable Job
// boundary. Uploaded image bytes are resolved by the worker immediately before
// constructing the bounded upstream request.
type nativeImageRequest struct {
	Images        []nativeImageReference `json:"images,omitempty"`
	Mask          *nativeImageReference  `json:"mask,omitempty"`
	Stream        *bool                  `json:"stream,omitempty"`
	PartialImages *int                   `json:"partial_images,omitempty"`
}

type nativeImageReference struct {
	ImageURL      string `json:"image_url,omitempty"`
	FileID        string `json:"file_id,omitempty"`
	ArtifactIndex *int   `json:"artifact_index,omitempty"`
	ArtifactMask  bool   `json:"artifact_mask,omitempty"`
}

func validateNativeReference(reference nativeImageReference, request media.Request, mask bool) error {
	count := 0
	if reference.ImageURL != "" {
		count++
		parsed, err := url.Parse(reference.ImageURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
			return errors.New("Invalid external image URL")
		}
	}
	if reference.FileID != "" {
		count++
	}
	if reference.ArtifactIndex != nil {
		count++
		if mask || *reference.ArtifactIndex < 0 || *reference.ArtifactIndex >= len(request.Inputs) {
			return errors.New("Invalid image Artifact position")
		}
	}
	if reference.ArtifactMask {
		count++
		if !mask || request.Mask == nil {
			return errors.New("Invalid mask Artifact reference")
		}
	}
	if count != 1 {
		return errors.New("Each image reference must identify exactly one URL, file, or Artifact")
	}
	return nil
}

func nativeOptions(request media.Request) nativeImageRequest {
	var native nativeImageRequest
	if request.NativeRequest != nil && request.NativeRequest.Protocol == "OPENAI" {
		_ = json.Unmarshal(request.NativeRequest.Body, &native)
	}
	return native
}

func addNativeOptions(body map[string]any, request media.Request) {
	native := nativeOptions(request)
	if native.Stream != nil {
		body["stream"] = *native.Stream
	}
	if native.PartialImages != nil {
		body["partial_images"] = *native.PartialImages
	}
}

func (executor *Executor) jsonEditRequest(ctx context.Context, snapshot provider.ExecutionSnapshot) (httpx.Request, error) {
	native := nativeOptions(snapshot.Request)
	if len(native.Images) == 0 {
		for index := range snapshot.Request.Inputs {
			native.Images = append(native.Images, nativeImageReference{ArtifactIndex: &index})
		}
		if snapshot.Request.Mask != nil {
			native.Mask = &nativeImageReference{ArtifactMask: true}
		}
	}
	if len(native.Images) == 0 {
		return httpx.Request{}, errors.New("edit requires at least one image reference")
	}
	remaining := executor.maxInputBytes
	resolve := func(reference nativeImageReference, mask bool) (map[string]string, error) {
		if err := validateNativeReference(reference, snapshot.Request, mask); err != nil {
			return nil, err
		}
		if reference.ImageURL != "" {
			if _, err := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, media.ArtifactReference{SourceFormat: "URL"}, true, false); err != nil {
				return nil, fmt.Errorf("external image URL must be admitted as an Artifact before byte conversion: %w", err)
			}
			return map[string]string{"image_url": reference.ImageURL}, nil
		}
		if reference.FileID != "" {
			return map[string]string{"file_id": reference.FileID}, nil
		}
		var ref media.ArtifactReference
		if reference.ArtifactMask && snapshot.Request.Mask != nil {
			ref = *snapshot.Request.Mask
		} else if reference.ArtifactIndex != nil && *reference.ArtifactIndex >= 0 && *reference.ArtifactIndex < len(snapshot.Request.Inputs) {
			ref = snapshot.Request.Inputs[*reference.ArtifactIndex]
		} else {
			return nil, errors.New("invalid native image Artifact position")
		}
		format, err := provider.ReferenceFormat(snapshot.ProcessingPolicy.Media, ref, true, true)
		if err != nil {
			return nil, err
		}
		if format == "URL" {
			value, err := provider.ResolveInputURL(ctx, executor.inputResolver, snapshot, ref)
			if err != nil {
				return nil, err
			}
			return map[string]string{"image_url": value}, nil
		}
		if executor.inputResolver == nil {
			return nil, ErrInputResolverUnavailable
		}
		input, err := executor.inputResolver.Open(ctx, snapshot, ref)
		if err != nil {
			return nil, err
		}
		if input.Reader == nil {
			return nil, errors.New("native image input has no reader")
		}
		data, err := io.ReadAll(io.LimitReader(input.Reader, max(remaining, 0)+1))
		if err = errors.Join(err, input.Reader.Close()); err != nil {
			return nil, err
		}
		if int64(len(data)) > remaining {
			return nil, httpx.ErrRequestTooLarge
		}
		remaining -= int64(len(data))
		mime := input.MediaType
		if mime == "" {
			mime = ref.MediaType
		}
		if len(data) == 0 || !strings.HasPrefix(mime, "image/") || strings.ContainsAny(mime, ";,\r\n") {
			return nil, errors.New("invalid native image input")
		}
		return map[string]string{"image_url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}, nil
	}
	images := make([]map[string]string, 0, len(native.Images))
	for _, ref := range native.Images {
		image, err := resolve(ref, false)
		if err != nil {
			return httpx.Request{}, err
		}
		images = append(images, image)
	}
	body := map[string]any{"model": snapshot.UpstreamModelID, "prompt": snapshot.Request.Prompt, "images": images}
	addImageCount(body, snapshot.Request)
	if native.Mask != nil {
		mask, err := resolve(*native.Mask, true)
		if err != nil {
			return httpx.Request{}, err
		}
		body["mask"] = mask
	}
	executor.addOptions(body, snapshot.Request)
	addNativeOptions(body, snapshot.Request)
	body, err := provider.ApplyRequestBody(snapshot, executor.protocol, body)
	if err != nil {
		return httpx.Request{}, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return httpx.Request{}, err
	}
	if int64(len(encoded)) > executor.maxInputBytes {
		return httpx.Request{}, httpx.ErrRequestTooLarge
	}
	endpoint, err := httpx.JoinURL(executor.baseURL, "/images/edits")
	if err != nil {
		return httpx.Request{}, err
	}
	return httpx.Request{Method: http.MethodPost, URL: endpoint, Header: withContentType(executor.authHeaders(snapshot.ProviderIdempotencyKey), "application/json"), Body: bytes.NewReader(encoded), ContentLength: int64(len(encoded))}, nil
}
