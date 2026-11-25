package plugin

// These opt-in capabilities are exact wire contract versions. Request support
// means Decode produces or Plan/Submit consumes the authoritative image IR.
// Result support means Render consumes host-verified result IR. They do not
// authorize network access, asset ownership, or arbitrary extension semantics.
const (
	CapabilityImageRequest = "image.request/0.1.0-draft.1"
	CapabilityImageResult  = "image.result/0.1.0-draft.1"
)
