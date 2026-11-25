package media

import ic "github.com/yukkcat/media2api/sdk/imagecontract"

// ImageExtensions are protocol metadata inside the image contract, never an
// alternative media source. Artifact identity and bytes remain host-owned.
type ImageExtension = ic.Extension

func CloneImageExtensions(values []ImageExtension) []ImageExtension {
	if values == nil {
		return nil
	}
	result := make([]ImageExtension, len(values))
	for i, v := range values {
		result[i] = v
		result[i].Value = append([]byte(nil), v.Value...)
	}
	return result
}

func ValidateImageExtensions(values []ImageExtension) error {
	if len(values) == 0 {
		return nil
	}
	return ValidateImageResult(ic.Result{SchemaVersion: ic.ResultVersion, Kind: "image", Outcome: "no_output", Issues: []ic.Issue{{Code: "metadata", Message: "Metadata awaiting artifact verification"}}, Extensions: values})
}
