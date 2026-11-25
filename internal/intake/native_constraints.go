package intake

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
)

// Native references do not all enter Artifact preparation. Count the logical
// image placements that the provider receives, without counting their durable
// Artifact slots a second time. Reusing one slot twice is still two placements.
type nativeRequestConstraints struct {
	inputs int
	mask   bool
}

func requestNativeConstraints(request media.Request) (nativeRequestConstraints, map[string]any, error) {
	constraints := nativeRequestConstraints{inputs: len(request.Inputs), mask: request.Mask != nil}
	if request.NativeRequest == nil {
		return constraints, nil, nil
	}
	var body map[string]any
	decoder := json.NewDecoder(bytes.NewReader(request.NativeRequest.Body))
	decoder.UseNumber()
	if err := decoder.Decode(&body); err != nil || body == nil {
		return constraints, nil, &fieldViolation{param: "native_request", message: "Native request must contain an object"}
	}
	used := make(map[int]struct{})
	bind := func(index int) error {
		if index < 0 || index >= len(request.Inputs) {
			return &fieldViolation{param: "native_request", message: "Native image reference is outside input Artifact bounds"}
		}
		used[index] = struct{}{}
		return nil
	}
	switch request.NativeRequest.Protocol {
	case "OPENAI":
		if value, exists := body["images"]; exists {
			images, ok := value.([]any)
			if !ok {
				return constraints, nil, &fieldViolation{param: "images", message: "Native images must be an array"}
			}
			constraints.inputs += len(images)
			for _, value := range images {
				reference, ok := value.(map[string]any)
				if !ok {
					return constraints, nil, &fieldViolation{param: "images", message: "Native image reference must be an object"}
				}
				if value, exists := reference["artifact_index"]; exists {
					number, ok := value.(json.Number)
					index, err := strconv.Atoi(number.String())
					if !ok || err != nil {
						return constraints, nil, &fieldViolation{param: "images", message: "Native image Artifact position must be an integer"}
					}
					if err := bind(index); err != nil {
						return constraints, nil, err
					}
				}
			}
		}
		constraints.mask = constraints.mask || body["mask"] != nil
	case "GEMINI":
		bindings := make(map[string]int, len(request.NativeRequest.Images))
		for _, binding := range request.NativeRequest.Images {
			bindings[binding.Pointer] = binding.Index
		}
		var walk func(any, string) error
		walk = func(value any, pointer string) error {
			switch node := value.(type) {
			case []any:
				for index, child := range node {
					if err := walk(child, pointer+"/"+strconv.Itoa(index)); err != nil {
						return err
					}
				}
			case map[string]any:
				for key, child := range node {
					childPointer := pointer + "/" + strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
					if key == "inlineData" || key == "fileData" {
						if _, ok := child.(map[string]any); !ok {
							return &fieldViolation{param: "contents", message: "Native image data must be an object"}
						}
						constraints.inputs++
						if key == "inlineData" {
							if index, bound := bindings[childPointer+"/data"]; bound {
								if err := bind(index); err != nil {
									return err
								}
							}
						}
						continue
					}
					if err := walk(child, childPointer); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(body, ""); err != nil {
			return constraints, nil, err
		}
	}
	constraints.inputs -= len(used)
	return constraints, body, nil
}

func nativeDimensionViolation(width, height int, capabilities Capabilities) error {
	if capabilities.MaxWidth > 0 && width > capabilities.MaxWidth {
		return &fieldViolation{param: "output.width", message: fmt.Sprintf("Public Model allows width up to %d", capabilities.MaxWidth)}
	}
	if capabilities.MaxHeight > 0 && height > capabilities.MaxHeight {
		return &fieldViolation{param: "output.height", message: fmt.Sprintf("Public Model allows height up to %d", capabilities.MaxHeight)}
	}
	return nil
}

// These are the documented native image sizes, not limits on custom Provider
// aliases. 4K is a resolution class: a 16:9 4K image is 5504 x 3072, not 4096
// pixels on its long edge. Values mirror Google's image-generation size table.
// https://ai.google.dev/gemini-api/docs/generate-content/image-generation
var geminiNativeDimensions = map[string][4][2]int{
	"1:1":  {{512, 512}, {1024, 1024}, {2048, 2048}, {4096, 4096}},
	"1:4":  {{256, 1024}, {512, 2048}, {1024, 4096}, {2048, 8192}},
	"1:8":  {{192, 1536}, {384, 3072}, {768, 6144}, {1536, 12288}},
	"2:3":  {{424, 632}, {848, 1264}, {1696, 2528}, {3392, 5056}},
	"3:2":  {{632, 424}, {1264, 848}, {2528, 1696}, {5056, 3392}},
	"3:4":  {{448, 600}, {896, 1200}, {1792, 2400}, {3584, 4800}},
	"4:1":  {{1024, 256}, {2048, 512}, {4096, 1024}, {8192, 2048}},
	"4:3":  {{600, 448}, {1200, 896}, {2400, 1792}, {4800, 3584}},
	"4:5":  {{464, 576}, {928, 1152}, {1856, 2304}, {3712, 4608}},
	"5:4":  {{576, 464}, {1152, 928}, {2304, 1856}, {4608, 3712}},
	"8:1":  {{1536, 192}, {3072, 384}, {6144, 768}, {12288, 1536}},
	"9:16": {{384, 688}, {768, 1376}, {1536, 2752}, {3072, 5504}},
	"16:9": {{688, 384}, {1376, 768}, {2752, 1536}, {5504, 3072}},
	// The official 21:9 / 512 entry conflicts with its own aspect ratio. Do not
	// enforce guessed dimensions for that entry.
	"21:9": {{0, 0}, {1584, 672}, {3168, 1344}, {6336, 2688}},
}

var geminiNativeRatioNames = map[string]string{
	"ASPECT_RATIO_ONE_BY_ONE": "1:1", "ASPECT_RATIO_ONE_BY_FOUR": "1:4", "ASPECT_RATIO_ONE_BY_EIGHT": "1:8",
	"ASPECT_RATIO_TWO_BY_THREE": "2:3", "ASPECT_RATIO_THREE_BY_TWO": "3:2", "ASPECT_RATIO_THREE_BY_FOUR": "3:4",
	"ASPECT_RATIO_FOUR_BY_ONE": "4:1", "ASPECT_RATIO_FOUR_BY_THREE": "4:3", "ASPECT_RATIO_FOUR_BY_FIVE": "4:5",
	"ASPECT_RATIO_FIVE_BY_FOUR": "5:4", "ASPECT_RATIO_EIGHT_BY_ONE": "8:1", "ASPECT_RATIO_NINE_BY_SIXTEEN": "9:16",
	"ASPECT_RATIO_SIXTEEN_BY_NINE": "16:9", "ASPECT_RATIO_TWENTY_ONE_BY_NINE": "21:9",
}

func validateNativeGeminiDimensions(request media.Request, native nativeRequestConstraints, body map[string]any, capabilities Capabilities) error {
	if request.NativeRequest == nil || request.NativeRequest.Protocol != "GEMINI" {
		return nil
	}
	config, _ := body["generationConfig"].(map[string]any)
	imageConfig, _ := config["imageConfig"].(map[string]any)
	responseFormat, _ := config["responseFormat"].(map[string]any)
	responseImage, _ := responseFormat["image"].(map[string]any)
	for _, image := range []map[string]any{imageConfig, responseImage} {
		ratio, _ := image["aspectRatio"].(string)
		if normalized, exists := geminiNativeRatioNames[ratio]; exists {
			ratio = normalized
		}
		if ratio == "ASPECT_RATIO_UNSPECIFIED" {
			ratio = ""
		}
		if ratio != "" && len(capabilities.AllowedAspectRatios) > 0 {
			allowed := false
			for _, value := range capabilities.AllowedAspectRatios {
				allowed = allowed || value == ratio
			}
			if !allowed {
				return &fieldViolation{param: "output.aspect_ratio", message: "Public Model does not support the requested aspect ratio"}
			}
		}
		resolution, _ := image["imageSize"].(string)
		size := -1
		switch resolution {
		case "512", "IMAGE_SIZE_FIVE_TWELVE":
			size = 0
		case "1K", "IMAGE_SIZE_ONE_K":
			size = 1
		case "2K", "IMAGE_SIZE_TWO_K":
			size = 2
		case "4K", "IMAGE_SIZE_FOUR_K":
			size = 3
		}
		// An omitted resolution may target a legacy model with a different
		// pixel table. Preserve that upstream default rather than guessing it.
		if size < 0 {
			continue
		}
		if ratio == "" && native.inputs == 0 && body["cachedContent"] == nil {
			ratio = "1:1"
		}
		if dimensions, known := geminiNativeDimensions[ratio]; known {
			if err := nativeDimensionViolation(dimensions[size][0], dimensions[size][1], capabilities); err != nil {
				return err
			}
			continue
		}
		// With reference images the provider may select their aspect ratio.
		// Reject a resolution that cannot fit the configured bounds under any
		// documented ratio, without assuming a square image.
		if ratio == "" && capabilities.MaxWidth > 0 && capabilities.MaxHeight > 0 {
			fits := false
			for _, dimensions := range geminiNativeDimensions {
				fits = fits || nativeDimensionViolation(dimensions[size][0], dimensions[size][1], capabilities) == nil
			}
			if !fits {
				return &fieldViolation{param: "output.width", message: "Requested image resolution exceeds the Public Model dimension limits"}
			}
		}
	}
	return nil
}
