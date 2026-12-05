package geminiin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/inputsource"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

const (
	clientProtocol        = "GEMINI"
	clientAdapterRevision = "gemini-generate-content-client/v1"
)

func clientProtocolIdentity() intake.ClientProtocolIdentity {
	return intake.ClientProtocolIdentity{Protocol: clientProtocol, AdapterRevision: clientAdapterRevision}
}

func toCreateCommand(request generated.GenerateContentRequestObject) (intake.CreateCommand, []generated.Blob, error) {
	if request.Body == nil {
		return intake.CreateCommand{}, nil, intake.NewFault(intake.FaultBadRequest, "missing_request_body", "Request body is required", "")
	}
	count, aspectRatio, err := imageOutput(request.Body.GenerationConfig)
	if err != nil {
		return intake.CreateCommand{}, nil, err
	}
	encoded, err := json.Marshal(request.Body)
	if err != nil {
		return intake.CreateCommand{}, nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return intake.CreateCommand{}, nil, err
	}
	known, extras, err := media.SplitProtocolParameters(clientProtocol, fields, func(name string) bool {
		switch name {
		case "contents", "generationConfig", "systemInstruction", "tools", "toolConfig", "safetySettings", "cachedContent":
			return true
		default:
			return false
		}
	})
	if err != nil {
		return intake.CreateCommand{}, nil, contentFault("", err.Error())
	}
	encoded, err = json.Marshal(known)
	if err != nil {
		return intake.CreateCommand{}, nil, err
	}
	var body map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil {
		return intake.CreateCommand{}, nil, err
	}
	submissionID := clienthttp.NewSubmissionID("gem_")
	command := intake.CreateCommand{
		SubmissionID:   submissionID,
		ClientProtocol: clientProtocolIdentity(), Delivery: intake.DeliveryBase64,
		CanonicalRequest: media.Request{Kind: media.KindImage, Operation: media.OperationGenerate,
			PublicModelID: request.Model, ExtraParameters: extras, Output: media.OutputOptions{Count: count, AspectRatio: aspectRatio}},
	}
	images := make([]generated.Blob, 0)
	native := &media.ProtocolPayload{Protocol: clientProtocol}
	texts := make([]string, 0)
	contents, _ := body["contents"].([]any)
	if len(contents) == 0 {
		return command, nil, contentFault("contents", "At least one content is required")
	}
	for ci, value := range contents {
		content, ok := value.(map[string]any)
		if !ok {
			return command, nil, contentFault("contents", "Content must be an object")
		}
		if err := mapNativeContent(content, "/contents/"+strconv.Itoa(ci), &texts); err != nil {
			return command, nil, err
		}
	}
	if content, ok := body["systemInstruction"].(map[string]any); ok {
		if err := mapNativeContent(content, "/systemInstruction", &texts); err != nil {
			return command, nil, err
		}
	}
	if err := extractNativeImages(body, "", &command, native, &images); err != nil {
		return command, nil, err
	}
	if len(images) > maxInputImages {
		return command, nil, contentFault("contents", "At most 16 input images are supported")
	}
	command.CanonicalRequest.Prompt = strings.Join(texts, "\n\n")
	if len(contents) == 1 && len(texts) == 1 {
		content := contents[0].(map[string]any)
		parts := content["parts"].([]any)
		if text, ok := parts[0].(map[string]any)["text"].(string); ok {
			command.CanonicalRequest.Prompt = text
		}
	}
	if len(images) != 0 {
		command.CanonicalRequest.Operation = media.OperationEdit
	}
	native.Body, err = json.Marshal(body)
	if err != nil {
		return command, nil, err
	}
	if err := native.Validate(len(images)); err != nil {
		return command, nil, contentFault("contents", "Native request metadata exceeds its bound or contains invalid image bindings")
	}
	command.CanonicalRequest.NativeRequest = native
	command.CanonicalRequest.ImageSemantics = &media.ImageSemantics{Base64Result: true}
	return command, images, nil
}

// The canonical prompt is an admission summary; the ordered native contents
// remain authoritative for Gemini execution, including model turns and signatures.
func mapNativeContent(content map[string]any, pointer string, texts *[]string) error {
	parts, _ := content["parts"].([]any)
	if len(parts) == 0 {
		return contentFault(pointer, "Content requires parts")
	}
	for pi, value := range parts {
		part, ok := value.(map[string]any)
		if !ok {
			return contentFault(pointer, "Part must be an object")
		}
		partPointer := pointer + "/parts/" + strconv.Itoa(pi)
		payloads := 0
		for _, name := range []string{"text", "inlineData", "fileData", "functionCall", "functionResponse", "executableCode", "codeExecutionResult"} {
			if _, exists := part[name]; exists {
				payloads++
			}
		}
		if payloads != 1 {
			return contentFault(partPointer, "Each Gemini part must contain exactly one content payload")
		}
		if text, ok := part["text"].(string); ok && strings.TrimSpace(text) != "" {
			*texts = append(*texts, strings.TrimSpace(text))
		}
	}
	return nil
}

// Function responses may contain their own image parts. Walk the complete
// request so no inline media bytes remain hidden in the durable JSON envelope.
func extractNativeImages(value any, pointer string, command *intake.CreateCommand, native *media.ProtocolPayload, images *[]generated.Blob) error {
	switch node := value.(type) {
	case []any:
		for index, child := range node {
			if err := extractNativeImages(child, pointer+"/"+strconv.Itoa(index), command, native, images); err != nil {
				return err
			}
		}
	case map[string]any:
		inline, isInline := node["inlineData"].(map[string]any)
		file, isFile := node["fileData"].(map[string]any)
		if isInline || isFile {
			if isInline && isFile {
				return contentFault(pointer, "Image part cannot contain both inlineData and fileData")
			}
			index := len(*images)
			var blob generated.Blob
			if isInline {
				encoded, _ := json.Marshal(inline)
				if err := json.Unmarshal(encoded, &blob); err != nil {
					return contentFault(pointer, "Inline image Base64 is invalid")
				}
				inline["data"] = ""
			} else {
				uri, _ := file["fileUri"].(string)
				mimeType, _ := file["mimeType"].(string)
				canonicalMIME := ""
				if strings.TrimSpace(mimeType) != "" {
					var mimeErr error
					canonicalMIME, mimeErr = inputsource.CanonicalMultimodalInputMediaType(mimeType)
					if mimeErr != nil {
						return contentFault(pointer+"/fileData/mimeType", "Gemini fileData mimeType must be a supported image, PDF, or video type")
					}
					file["mimeType"] = canonicalMIME
					mimeType = canonicalMIME
				}
				parsed, err := url.Parse(uri)
				if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "gs") || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
					return contentFault(pointer+"/fileData/fileUri", "Gemini fileUri must be an HTTPS or gs:// URI")
				}
				// Google Files API, GCS URIs, YouTube URLs, and non-image PDF/video URLs
				// remain native fileData references for Gemini upstreams to resolve.
				if parsed.Scheme == "gs" ||
					isGoogleFilesAPIURI(parsed) ||
					isYouTubeVideoURI(parsed) ||
					canonicalMIME == "application/pdf" ||
					strings.HasPrefix(canonicalMIME, "video/") {
					command.CanonicalRequest.Operation = media.OperationEdit
					return nil
				}
				placeholder := fmt.Sprintf("gemini-file-%d", index)
				command.InputPreparations = append(command.InputPreparations, intake.InputPreparationRequest{
					PlaceholderArtifactID: placeholder, SourceURL: uri, DeclaredMediaType: mimeType,
					Role: intake.InputPreparationRoleInput, Position: index,
				})
				blob.MimeType = mimeType
				delete(node, "fileData")
				node["inlineData"] = map[string]any{"mimeType": mimeType, "data": ""}
			}
			*images = append(*images, blob)
			native.Images = append(native.Images, media.ProtocolImageBinding{Pointer: pointer + "/inlineData/data", Index: index})
		}
		// Stable key traversal makes Artifact indices deterministic for request
		// hashes while preserving all array/content ordering.
		keys := make([]string, 0, len(node))
		for key := range node {
			if key != "inlineData" && key != "fileData" {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			escaped := strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
			if err := extractNativeImages(node[key], pointer+"/"+escaped, command, native, images); err != nil {
				return err
			}
		}
	}
	return nil
}

func imageOutput(config *generated.GenerationConfig) (int, string, error) {
	count, ratio := 1, ""
	if config == nil {
		return count, ratio, nil
	}
	if config.CandidateCount != nil {
		// Keep the existing admission/finance reservation hint for native Jobs.
		// ImageContract.Output.Count is auto: candidateCount is preserved as a
		// Gemini control and must never be encoded as OpenAI n.
		count = *config.CandidateCount
	}
	if count < 1 || count > 10 {
		return 0, "", contentFault("generationConfig.candidateCount", "candidateCount must be between 1 and 10")
	}
	if config.ImageConfig != nil {
		if config.ImageConfig.AspectRatio != nil {
			ratio = string(*config.ImageConfig.AspectRatio)
		}

		if config.ImageConfig.ImageSize != nil {
			switch string(*config.ImageConfig.ImageSize) {
			case "512", "1K", "2K", "4K":
			default:
				return 0, "", contentFault("generationConfig.imageConfig.imageSize", "imageSize must be 512, 1K, 2K or 4K")
			}
		}
	}
	return count, ratio, nil
}

func contentFault(param, message string) error {
	return intake.NewFault(intake.FaultBadRequest, "invalid_content_part", message, param)
}

func isGoogleFilesAPIURI(parsed *url.URL) bool {
	if !strings.EqualFold(parsed.Hostname(), "generativelanguage.googleapis.com") {
		return false
	}
	return strings.HasPrefix(parsed.Path, "/v1beta/files/") ||
		strings.HasPrefix(parsed.Path, "/v1/files/") ||
		strings.HasPrefix(parsed.Path, "/upload/v1beta/files/")
}

func isYouTubeVideoURI(parsed *url.URL) bool {
	if !strings.EqualFold(parsed.Scheme, "https") {
		return false
	}
	switch strings.ToLower(parsed.Hostname()) {
	case "youtube.com", "www.youtube.com", "m.youtube.com", "youtu.be":
		return true
	default:
		return false
	}
}
