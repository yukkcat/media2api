package channelpolicy

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// SupplierImageRequest applies only the frozen supplier-side constraints.
// Routing preflight and live execution must inspect the same wire intent.
func SupplierImageRequest(r media.Request, p Media) media.Request {
	if r.Kind != media.KindImage {
		return r
	}
	mark := func(path string) {
		if !slices.Contains(r.ImageRulePaths, path) {
			r.ImageRulePaths = append(slices.Clone(r.ImageRulePaths), path)
		}
	}
	isUnit := p.LocalImageTotal > 0
	nativeGemini := r.NativeRequest != nil && strings.EqualFold(r.NativeRequest.Protocol, "GEMINI")
	if isUnit || (p.CountMode == "LOCAL" && !nativeGemini) {
		auto := r.ImageContract != nil && r.ImageContract.Output.Count.Mode == "auto"
		requested := r.Output.Count
		if auto {
			requested = 0
		}
		n := EffectiveCount(requested, max(1, p.DefaultCount), p.MaxCount, p)
		if isUnit {
			n = 1
			r.LocalImageIndex = p.LocalImageIndex
			mark("output.count")
		}
		if isUnit || auto || n != r.Output.Count {
			r.Output.Count = n
			if r.ImageContract != nil {
				r.ImageContract = media.CloneImageRequest(r.ImageContract)
				r.ImageContract.Output.Count = ic.Count{Mode: "exact", Value: &n}
			}
		}
	}
	if p.ResponseFormatMode == "LOCAL" {
		r.RequestedDelivery = ""
		if _, exists := r.ProviderOptions["response_format"]; exists {
			cloned := make(map[string]json.RawMessage, len(r.ProviderOptions))
			for k, v := range r.ProviderOptions {
				if k != "response_format" {
					cloned[k] = v
				}
			}
			r.ProviderOptions = cloned
		}
	}
	if p.OutputFormatMode == "LOCAL" {
		if p.OutputFormat == "NONE" && preservesUpstreamAnimationOrVectorFormat(r) {
			return r
		}
		if r.ImageContract != nil {
			clonedContract := media.CloneImageRequest(r.ImageContract)
			clonedContract.Output.MediaType = nil
			stripContractOutputCompression(clonedContract)
			r.ImageContract = clonedContract
		}
		if _, hasFormat := r.ProviderOptions["output_format"]; hasFormat {
			r.ProviderOptions = withoutProviderOptions(r.ProviderOptions, "output_format", "output_compression", "frame_count", "frame_duration_ms")
		} else if _, hasCompression := r.ProviderOptions["output_compression"]; hasCompression {
			r.ProviderOptions = withoutProviderOptions(r.ProviderOptions, "output_compression", "frame_count", "frame_duration_ms")
		}
		mark("output.media_type")
	}
	return r
}

func withoutProviderOptions(source map[string]json.RawMessage, keys ...string) map[string]json.RawMessage {
	cloned := make(map[string]json.RawMessage, len(source))
	for k, v := range source {
		if !slices.Contains(keys, k) {
			cloned[k] = v
		}
	}
	if len(cloned) == 0 {
		return nil
	}
	return cloned
}

func stripContractOutputCompression(contract *ic.Request) {
	if contract == nil || len(contract.Extensions) == 0 {
		return
	}
	filtered := make([]ic.Extension, 0, len(contract.Extensions))
	for _, ext := range contract.Extensions {
		if ext.Namespace != "media2api.openai.options" {
			filtered = append(filtered, ext)
			continue
		}
		var opts map[string]json.RawMessage
		if json.Unmarshal(ext.Value, &opts) != nil {
			filtered = append(filtered, ext)
			continue
		}
		delete(opts, "output_compression")
		delete(opts, "frame_count")
		delete(opts, "frame_duration_ms")
		if len(opts) == 0 {
			continue
		}
		encoded, err := json.Marshal(opts)
		if err != nil {
			filtered = append(filtered, ext)
			continue
		}
		ext.Value = encoded
		filtered = append(filtered, ext)
	}
	contract.Extensions = filtered
}

func preservesUpstreamAnimationOrVectorFormat(r media.Request) bool {
	if r.ImageContract != nil && r.ImageContract.Output.MediaType != nil {
		switch strings.ToLower(strings.TrimSpace(*r.ImageContract.Output.MediaType)) {
		case "image/svg+xml", "image/gif":
			return true
		}
	}
	if raw, ok := r.ProviderOptions["output_format"]; ok {
		var format string
		if json.Unmarshal(raw, &format) == nil {
			switch strings.ToLower(strings.TrimSpace(format)) {
			case "svg", "svg+xml", "gif":
				return true
			}
		}
	}
	return false
}
