package openaiin

// requestErrorParam translates shared execution fields back to the image
// request contract. Unknown fields retain their diagnostic meaning instead of
// inventing a client parameter by stripping an arbitrary prefix.
func requestErrorParam(param string) string {
	switch param {
	case "output.width", "output.height", "output.aspect_ratio":
		return "size"
	case "output.count":
		return "n"
	case "output.quality":
		return "quality"
	case "input.mask":
		return "mask"
	case "provider_options.response_format":
		return "response_format"
	case "provider_options.style":
		return "style"
	case "provider_options.background":
		return "background"
	case "provider_options.output_format":
		return "output_format"
	case "provider_options.output_compression":
		return "output_compression"
	case "provider_options.frame_count":
		return "frame_count"
	case "provider_options.frame_duration_ms":
		return "frame_duration_ms"
	case "provider_options.moderation":
		return "moderation"
	case "provider_options.user":
		return "user"
	case "provider_options.input_fidelity":
		return "input_fidelity"
	default:
		return param
	}
}
