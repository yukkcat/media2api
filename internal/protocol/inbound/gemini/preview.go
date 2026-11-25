package geminiin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/requestjson"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
)

func DecodeImagePreview(raw []byte, model string) (media.Request, error) {
	spec, err := generated.GetSpec()
	if err != nil {
		return media.Request{}, err
	}
	if err := requestjson.Validate(raw, spec.Components.Schemas["GenerateContentRequest"].Value); err != nil {
		return media.Request{}, err
	}
	var body generated.GenerateContentRequest
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&body); err != nil {
		return media.Request{}, err
	}
	if d.Decode(new(any)) != io.EOF {
		return media.Request{}, fmt.Errorf("trailing JSON")
	}
	command, images, err := toCreateCommand(generated.GenerateContentRequestObject{Model: model, Body: &body})
	if err != nil {
		return media.Request{}, err
	}
	if len(command.InputPreparations) != 0 {
		return media.Request{}, fmt.Errorf("preview cannot read provider files or remote images")
	}
	for _, image := range images {
		ref, err := previewassets.Match(image.Data, image.MimeType)
		if err != nil {
			return media.Request{}, err
		}
		command.CanonicalRequest.Inputs = append(command.CanonicalRequest.Inputs, ref)
	}
	r := command.CanonicalRequest
	if err := r.BindImageContract("GEMINI"); err != nil {
		return r, err
	}
	if r.ImageContract == nil {
		return r, fmt.Errorf("request cannot be represented by the image intermediate contract")
	}
	return r, r.ValidatePayload()
}

func RenderImageResult(source jobcontrol.Job, artifacts []jobcontrol.Artifact) (generated.GenerateContentResponse, error) {
	return renderContent(source, artifacts)
}
