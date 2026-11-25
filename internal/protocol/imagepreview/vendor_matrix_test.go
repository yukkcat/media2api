package imagepreview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/protocol/previewassets"
)

func TestAllImageProtocolDirectionsViaIntermediateContract(t *testing.T) {
	// Exercise the production decoders and encoders, including same-protocol
	// requests. The only media are the in-process preview fixtures.
	for _, edit := range []bool{false, true} {
		refs := []string{}
		for _, sample := range previewassets.Samples() {
			refs = append(refs, "data:"+sample.MediaType+";base64,"+sample.Base64)
		}
		requests := map[string]map[string]any{
			"RECRAFT_IMAGES":     {"model": "image-demo", "prompt": "draw a lake", "size": "1536x1024", "n": 1},
			"FIREFLY_IMAGES":     {"modelId": "image-demo", "prompt": "draw a lake", "aspectRatio": "3:2", "resolutionLevel": "1MP", "numVariations": 1},
			"FLUX_IMAGES":        {"model": "image-demo", "prompt": "draw a lake", "width": 1536, "height": 1024},
			"STABILITY_IMAGES":   {"model": "image-demo", "prompt": "draw a lake", "aspect_ratio": "3:2", "seed": 0},
			"HUNYUAN_IMAGES":     {"model": "image-demo", "Prompt": "draw a lake", "Resolution": "1536:1024", "Num": 1},
			"ZHIPU_IMAGES":       {"model": "image-demo", "prompt": "draw a lake", "size": "1536x1024", "watermark_enabled": false},
			"MINIMAX_IMAGES":     {"model": "image-demo", "prompt": "draw a lake", "width": 1536, "height": 1024, "n": 1},
			"JIMENG_IMAGES":      {"req_key": "image-demo", "prompt": "draw a lake", "force_single": true, "width": 1536, "height": 1024},
			"OPENAI":             {"model": "image-demo", "prompt": "draw a lake", "n": 1, "size": "1536x1024"},
			"GEMINI":             {"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "draw a lake"}}}}, "generationConfig": map[string]any{"responseModalities": []string{"IMAGE"}}},
			"QWEN_IMAGES":        {"model": "image-demo", "prompt": "draw a lake", "n": 1, "size": "1536x1024", "negative_prompt": "blur", "seed": 7},
			"SEEDREAM_IMAGES":    {"model": "image-demo", "prompt": "draw a lake", "size": "1536x1024", "watermark": false, "seed": 7},
			"IMAGEN_IMAGES":      {"instances": []any{map[string]any{"prompt": "draw a lake"}}, "parameters": map[string]any{"sampleCount": 1, "aspectRatio": "3:2", "sampleImageSize": "1K"}},
			"IDEOGRAM_V4_IMAGES": {"text_prompt": "draw a lake", "resolution": "1536x1024"},
			"GROK_IMAGES":        {"model": "image-demo", "prompt": "draw a lake", "n": 1, "aspect_ratio": "3:2", "resolution": "1k"},
		}

		for _, protocol := range []string{"WAN_IMAGES", "QWEN_NATIVE_IMAGES"} {
			content := []any{map[string]any{"text": "draw a lake"}}
			if edit {
				for _, ref := range refs {
					content = append(content, map[string]any{"image": ref})
				}
			}
			requests[protocol] = map[string]any{"model": "image-demo", "input": map[string]any{"messages": []any{map[string]any{"role": "user", "content": content}}}, "parameters": map[string]any{"n": 1, "size": "1536*1024", "negative_prompt": "blur", "seed": 0}}
		}
		if edit {
			var openImages, grokImages []map[string]string
			parts := []any{map[string]any{"text": "draw a lake"}}
			for _, ref := range refs {
				openImages = append(openImages, map[string]string{"image_url": ref})
				grokImages = append(grokImages, map[string]string{"url": ref})
				_, b64, _ := strings.Cut(ref, ",")
				parts = append(parts, map[string]any{"inlineData": map[string]string{"mimeType": "image/png", "data": b64}})
			}
			requests["RECRAFT_IMAGES"]["image_url"] = refs[0]
			requests["RECRAFT_IMAGES"]["strength"] = 0.5
			requests["FIREFLY_IMAGES"]["referenceBlobs"] = []any{map[string]any{"source": map[string]string{"url": refs[0]}, "usage": "general"}}
			requests["STABILITY_IMAGES"]["image"] = refs[0]
			requests["MINIMAX_IMAGES"]["subject_reference"] = []any{map[string]string{"type": "character", "image_file": refs[0]}, map[string]string{"type": "character", "image_file": refs[1]}}
			requests["FLUX_IMAGES"]["input_image"] = refs[0]
			requests["FLUX_IMAGES"]["input_image_2"] = refs[1]
			requests["HUNYUAN_IMAGES"]["ContentImage"] = map[string]string{"Url": refs[0]}
			requests["OPENAI"]["images"] = openImages
			requests["GEMINI"]["contents"] = []any{map[string]any{"role": "user", "parts": parts}}
			requests["QWEN_IMAGES"]["image"] = refs
			requests["JIMENG_IMAGES"]["image_urls"] = refs
			requests["SEEDREAM_IMAGES"]["image"] = refs
			requests["GROK_IMAGES"]["images"] = grokImages
			requests["IDEOGRAM_V4_IMAGES"]["image"] = refs[0]
			requests["WAN_IMAGES"] = map[string]any{"model": "image-demo", "input": map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"text": "draw a lake"}, map[string]any{"image": refs[0]}, map[string]any{"image": refs[1]}}}}}, "parameters": map[string]any{"n": 1, "size": "1536*1024"}}
		}
		for source, body := range requests {
			for _, target := range []string{"OPENAI", "GEMINI", "QWEN_IMAGES", "QWEN_NATIVE_IMAGES", "SEEDREAM_IMAGES", "GROK_IMAGES", "WAN_IMAGES", "IMAGEN_IMAGES", "IDEOGRAM_V4_IMAGES", "JIMENG_IMAGES", "FLUX_IMAGES", "STABILITY_IMAGES", "HUNYUAN_IMAGES", "ZHIPU_IMAGES", "MINIMAX_IMAGES", "RECRAFT_IMAGES", "FIREFLY_IMAGES"} {
				if edit && (source == "IMAGEN_IMAGES" || source == "ZHIPU_IMAGES") {
					continue
				}
				name := source + "_to_" + target
				if edit {
					name += "/edit"
				} else {
					name += "/generate"
				}
				t.Run(name, func(t *testing.T) {
					raw, _ := json.Marshal(body)
					upstreamModel := "arbitrary-provider-model"
					if target == "STABILITY_IMAGES" && edit {
						upstreamModel = "ultra"
					}
					out := Convert(Input{ClientProtocol: source, ProviderProtocol: target, PublicModel: "image-demo", UpstreamModel: upstreamModel, Request: raw})
					if !out.Compatible {
						t.Fatalf("conversion failed: %+v", out.Issue)
					}
					if !strings.Contains(string(out.ImageRequest), `"schema_version"`) || !strings.Contains(string(out.ProviderRequest), "draw a lake") {
						t.Fatal("missing intermediate contract or prompt")
					}
					if edit && !out.SimulatedAssets {
						t.Fatal("reference images lost")
					}
					if edit {
						expected := 2
						if source == "STABILITY_IMAGES" || source == "RECRAFT_IMAGES" || source == "FIREFLY_IMAGES" || target == "RECRAFT_IMAGES" || target == "STABILITY_IMAGES" || source == "IDEOGRAM_V4_IMAGES" || target == "IDEOGRAM_V4_IMAGES" || source == "HUNYUAN_IMAGES" || target == "HUNYUAN_IMAGES" {
							expected = 1
						}
						if target == "IMAGEN_IMAGES" || target == "ZHIPU_IMAGES" {
							expected = 0
						}
						for i, sample := range previewassets.Samples() {
							value := sample.Base64
							if target == "FIREFLY_IMAGES" {
								value = "preview-upload-" + sample.ArtifactID
							}
							if target == "JIMENG_IMAGES" {
								value = "https://media2api.invalid/preview/" + sample.ArtifactID + ".png"
							}
							if strings.Contains(string(out.ProviderRequest), value) != (i < expected) {
								t.Fatalf("wrong projected reference count: %s", out.ProviderRequest)
							}
						}
						if target == "IMAGEN_IMAGES" && !strings.Contains(string(out.ProviderRequest), `"aspectRatio":"3:2"`) && source != "GEMINI" {
							t.Fatal("geometry lost while omitting references")
						}
					}
					if (target == "IDEOGRAM_V4_IMAGES" || target == "STABILITY_IMAGES") && !strings.Contains(string(out.ProviderRequest), `"encoding":"multipart/form-data"`) {
						t.Fatal("preview is not the native multipart shape")
					}
					if source == "SEEDREAM_IMAGES" && target == source && !strings.Contains(string(out.ProviderRequest), `"watermark":false`) {
						t.Fatal("same-protocol false option lost")
					}
					if source == "SEEDREAM_IMAGES" && target != source && strings.Contains(string(out.ProviderRequest), "watermark") {
						t.Fatal("foreign optional field leaked")
					}
				})
			}
		}
	}
}
