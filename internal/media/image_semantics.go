package media

// ImageSemantics is captured by ingress, before channel rules or defaults
// change an optional request. Only equivalent final-image counts qualify;
// candidate counts and group-generation bounds do not.
type ImageSemantics struct {
	// URLResult declares that a final URL returned by this adapter never has
	// to be re-projected as bytes by a subsequent request.
	URLResult bool `json:"url_result,omitempty"`
	// Base64Result declares a fixed inline-image response (including binary).
	Base64Result   bool         `json:"base64_result,omitempty"`
	Count          bool         `json:"count,omitempty"`
	CountDefaulted bool         `json:"count_defaulted,omitempty"`
	Formats        ImageFormats `json:"formats,omitempty"`
	Delivery       bool         `json:"delivery,omitempty"`
}

type ImageFormats uint8

const (
	FormatPNG ImageFormats = 1 << iota
	FormatJPEG
	FormatWebP
	RasterFormats = FormatPNG | FormatJPEG | FormatWebP
)

func FormatForMIME(mime string) ImageFormats {
	switch mime {
	case "image/png":
		return FormatPNG
	case "image/jpeg":
		return FormatJPEG
	case "image/webp":
		return FormatWebP
	}
	return 0
}

// DownstreamImageSemantics also covers requests stored before per-adapter
// declarations and route simulations without an HTTP adapter.
func (r Request) DownstreamImageSemantics(protocol string) ImageSemantics {
	if r.Kind != KindImage {
		return ImageSemantics{}
	}
	if r.ImageSemantics != nil {
		return *r.ImageSemantics
	}
	switch protocol {
	case "MEDIA2API", "":
		return ImageSemantics{Count: true, Formats: RasterFormats, Delivery: true}
	case "OPENAI":
		if r.NativeRequest != nil && r.NativeRequest.Stream {
			// Live preview events have fixed inline bytes and cannot be
			// aggregated or transcoded after artifact completion.
			return ImageSemantics{}
		}
		return ImageSemantics{Count: true, Formats: RasterFormats, Delivery: true}
	case "UNIFIED_ASYNC":
		return ImageSemantics{Count: true, Delivery: true}
	case "GEMINI":
		return ImageSemantics{}
	}
	// An undeclared SDK adapter can still opt into an actual mapped image
	// intention. Without a declaration do not invent omitted parameters.
	var semantics ImageSemantics
	if c := r.ImageContract; c != nil {
		semantics.Count = c.Output.Count.Mode == "exact"
		if c.Output.MediaType != nil {
			semantics.Formats = FormatForMIME(*c.Output.MediaType)
		}
	}
	return semantics
}
