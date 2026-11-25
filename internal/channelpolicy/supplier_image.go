package channelpolicy

import (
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
	}
	if p.OutputFormatMode == "LOCAL" {
		if r.ImageContract != nil && r.ImageContract.Output.MediaType != nil {
			r.ImageContract = media.CloneImageRequest(r.ImageContract)
			r.ImageContract.Output.MediaType = nil
		}
		mark("output.media_type")
	}
	return r
}
