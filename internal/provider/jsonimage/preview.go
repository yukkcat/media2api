package jsonimage

import (
	"bytes"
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

func FromProtocol(protocol string) (Vendor, bool) {
	for _, v := range Vendors() {
		if v.Protocol() == protocol {
			return v, true
		}
	}
	return "", false
}

func (v Vendor) DecodePreview(raw []byte, model string) (media.Request, error) {
	return v.DecodePreviewOperation(raw, model, "")
}

func (v Vendor) DecodePreviewOperation(raw []byte, model, operation string) (media.Request, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return media.Request{}, fmt.Errorf("expected an image request object")
	}
	if v == Jimeng && len(body["req_key"]) == 0 {
		body["req_key"], _ = json.Marshal(model)
	}
	if v == Firefly && len(body["modelId"]) == 0 {
		body["modelId"], _ = json.Marshal(model)
	}
	if _, ok := body["model"]; !ok && v != Firefly && (v != Stability || operation == "") {
		body["model"], _ = json.Marshal(model)
	}
	refs, err := v.ImageReferences(body)
	if err != nil {
		return media.Request{}, err
	}
	var inputs []media.ArtifactReference
	for _, ref := range refs {
		header, value, ok := strings.Cut(ref, ",")
		if !ok || !strings.HasPrefix(header, "data:") || !strings.HasSuffix(header, ";base64") {
			return media.Request{}, fmt.Errorf("preview accepts only built-in sample image data URLs")
		}
		data, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return media.Request{}, err
		}
		input, err := previewassets.Match(data, strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64"))
		if err != nil {
			return media.Request{}, err
		}
		inputs = append(inputs, input)
	}
	if v == Stability {
		if operation == "" && (model == "core" || model == "ultra" || model == "sd3" || strings.Contains(model, "/")) {
			operation, _ = StabilityOperation(model)
		}
		return DecodeStabilityRequest(body, inputs, model, operation)
	}
	return v.DecodeRequest(body, inputs)
}

func (v Vendor) PreviewImageRequest(request media.Request, model string) (json.RawMessage, []media.ImageOmission, error) {
	if request.ImageContract == nil {
		return nil, nil, fmt.Errorf("preview requires an image contract")
	}
	if err := previewassets.Validate(request); err != nil {
		return nil, nil, err
	}
	s := provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: v.AdapterRevision(), UpstreamModelID: model, Request: request}
	p, err := v.project(s.Capability())
	if err != nil {
		return nil, nil, err
	}
	e := Executor{config: Config{InputResolver: previewassets.Resolver{}, MaxInputBytes: 1 << 20}}
	images, err := e.readInputs(context.Background(), s, p.inputs)
	if err != nil {
		return nil, nil, err
	}
	if v == Firefly {
		for i, ref := range p.inputs {
			images[i] = "preview-upload-" + ref.ArtifactID
		}
	}
	if v == Jimeng {
		for i, ref := range p.inputs {
			images[i] = "https://media2api.invalid/preview/" + ref.ArtifactID + ".png"
		}
	}
	v.bindImages(&p, images)
	var omissions []media.ImageOmission
	for _, warning := range p.warnings {
		if strings.HasPrefix(warning, "Omitted ") {
			path, reason, _ := strings.Cut(strings.TrimPrefix(warning, "Omitted "), ": ")
			omissions = append(omissions, media.ImageOmission{Path: path, Reason: reason})
		}
	}
	raw, err := json.Marshal(p.body)
	if err != nil {
		return nil, nil, err
	}
	if v == Ideogram || v == Stability {
		var contentType string
		raw, contentType, err = v.encodeWireBody(p.body)
		if err != nil {
			return nil, nil, err
		}
		_, params, err := mime.ParseMediaType(contentType)
		if err != nil {
			return nil, nil, err
		}
		reader := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
		var parts []map[string]any
		for {
			part, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, nil, err
			}
			data, err := io.ReadAll(part)
			_ = part.Close()
			if err != nil {
				return nil, nil, err
			}
			item := map[string]any{"name": part.FormName()}
			if part.FileName() != "" {
				item["filename"], item["base64"] = part.FileName(), base64.StdEncoding.EncodeToString(data)
			} else {
				item["value"] = string(data)
			}
			parts = append(parts, item)
		}
		wire := map[string]any{"encoding": "multipart/form-data", "parts": parts}
		if v == Stability {
			wire["path"] = p.path
		}
		encoded, encodeErr := json.Marshal(wire)
		return encoded, omissions, encodeErr
	}
	return raw, omissions, err
}

// PreviewImageResponse reuses the completed-response normalization and output
// parser. It does not perform task polling, media downloads, or provider I/O.
func (v Vendor) PreviewImageResponse(raw []byte, maxBytes int64) (*provider.Completion, error) {
	if v == Jimeng {
		var envelope jimengEnvelope
		if json.Unmarshal(raw, &envelope) != nil || envelope.Code != 10000 || envelope.Data.Status != "done" {
			return nil, fmt.Errorf("preview requires a completed successful Jimeng response (code 10000, data.status done)")
		}
	}
	e := Executor{config: Config{Vendor: v, MaxOutputBytes: maxBytes}}
	return e.decode(httpx.Exchange{Body: raw}, projection{body: map[string]any{"output_format": "png"}}, provider.ExecutionSnapshot{})
}
