package openaiin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	generated "github.com/yukkcat/media2api/internal/generated/openaiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/requestjson"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
)

// DecodeImagePreview uses the production request schema and generation mapper. Preview has no
// Artifact Ingress authority; JSON edit accepts only built-in sample bytes.
func DecodeImagePreview(raw []byte, model string) (media.Request, error) {
	spec, err := generated.GetSpec()
	if err != nil {
		return media.Request{}, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return media.Request{}, err
	}
	if _, edit := fields["images"]; edit {
		return decodeEditPreview(raw, model)
	}
	if err := requestjson.Validate(raw, spec.Components.Schemas["ImageGenerationRequest"].Value); err != nil {
		return media.Request{}, err
	}
	var body generated.ImageGenerationRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		return media.Request{}, err
	}
	if d.Decode(new(any)) != io.EOF {
		return media.Request{}, fmt.Errorf("trailing JSON")
	}
	if body.Model == "" {
		body.Model = model
	}
	command, _, err := toCreateCommand(generated.CreateImageRequestObject{Body: &body})
	if err != nil {
		return media.Request{}, err
	}
	r := command.CanonicalRequest
	if err := r.BindImageContract("OPENAI"); err != nil {
		return r, err
	}
	if r.ImageContract == nil {
		return r, fmt.Errorf("request is outside non-stream image intermediate preview")
	}
	return r, r.ValidatePayload()
}

// RenderImageResult is shared by offline conformance and the production renderer.
func RenderImageResult(source jobcontrol.Job, artifacts []jobcontrol.Artifact, projection jobcontrol.Projection) (generated.ImagesResponse, error) {
	return renderImages(source, artifacts, projection)
}

func decodeEditPreview(raw []byte, model string) (media.Request, error) {
	spec, err := generated.GetSpec()
	if err != nil {
		return media.Request{}, err
	}
	if err := requestjson.Validate(raw, spec.Components.Schemas["ImageEditJSONRequest"].Value); err != nil {
		return media.Request{}, err
	}
	var body generated.ImageEditJSONRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		return media.Request{}, err
	}
	if body.Mask != nil {
		return media.Request{}, fmt.Errorf("preview does not support masks")
	}
	for _, ref := range body.Images {
		if ref.FileId != nil || ref.ImageUrl == nil || !strings.HasPrefix(*ref.ImageUrl, "data:") {
			return media.Request{}, fmt.Errorf("preview accepts only sample data URLs, not remote URLs or provider files")
		}
	}
	if body.Model == "" {
		body.Model = model
	}
	command, _, err := mapJSONEdit(body, 64<<10, 64<<10, func(_ intake.CreateCommand, file editFile, _ string, _ int) (media.ArtifactReference, error) {
		return previewassets.Match(file.data, file.mediaType)
	})
	if err != nil {
		return media.Request{}, err
	}
	r := command.CanonicalRequest
	if err := r.BindImageContract("OPENAI"); err != nil {
		return r, err
	}
	if r.ImageContract == nil {
		return r, fmt.Errorf("request is outside non-stream image intermediate preview")
	}
	return r, r.ValidatePayload()
}
