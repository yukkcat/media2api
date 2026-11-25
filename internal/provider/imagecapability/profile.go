// Package imagecapability evaluates Canonical Image Requests against one
// Provider Adapter's actual encoding surface. Evaluation is deterministic and
// performs no network, credential, or Artifact access.
package imagecapability

import (
	"bytes"
	"encoding/json"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

type OptionKind string

const (
	OptionString  OptionKind = "string"
	OptionNumber  OptionKind = "number"
	OptionInteger OptionKind = "integer"
)

type OptionRule struct {
	Kind       OptionKind
	Minimum    int64
	Maximum    int64
	HasMinimum bool
	HasMaximum bool
}

type OperationProfile struct {
	MinimumInputs       int
	MaximumInputs       int // -1 means unbounded.
	SupportsMask        bool
	SupportsNegative    bool
	SupportsDimensions  bool
	SupportsAspectRatio bool
	SupportsQuality     bool
	ProviderOptions     map[string]OptionRule
}

type Profile struct {
	Operations map[media.Operation]OperationProfile
}

func Evaluate(profile Profile, request media.Request) provider.CapabilityDecision {
	if request.Kind != media.KindImage {
		return unsupported("media_kind", "The selected Provider Route supports image requests only")
	}
	operation, ok := profile.Operations[request.Operation]
	if !ok {
		return unsupported("operation", "The selected Provider Route does not support this image operation")
	}
	if len(request.Inputs) < operation.MinimumInputs {
		return unsupported("inputs", "The selected Provider Route requires image input Artifacts for this operation")
	}
	if operation.MaximumInputs >= 0 && len(request.Inputs) > operation.MaximumInputs {
		return unsupported("inputs", "The selected Provider Route cannot encode these image input Artifacts")
	}
	if request.Mask != nil && !operation.SupportsMask {
		return unsupported("mask", "The selected Provider Route cannot encode an image mask for this operation")
	}
	if request.NegativePrompt != "" && !operation.SupportsNegative {
		return unsupported("negative_prompt", "The selected Provider Route cannot encode a negative prompt losslessly")
	}

	width, height := request.Output.Width, request.Output.Height
	if width > 0 != (height > 0) {
		param := "output.width"
		if height > 0 {
			param = "output.height"
		}
		return unsupported(param, "The selected Provider Route requires width and height together")
	}
	if width > 0 && !operation.SupportsDimensions {
		return unsupported("output.width", "The selected Provider Route cannot preserve exact output dimensions")
	}
	if request.Output.AspectRatio != "" {
		requestedRatio, valid := normalizedRatio(request.Output.AspectRatio)
		if !valid {
			return unsupported("output.aspect_ratio", "The output aspect ratio is not representable by this Provider Route")
		}
		if !operation.SupportsAspectRatio {
			// Exact dimensions losslessly imply their reduced aspect ratio. This
			// keeps OpenAI size requests lossless without sending a second field.
			if width == 0 || height == 0 || requestedRatio != ratioForDimensions(width, height) {
				return unsupported("output.aspect_ratio", "The selected Provider Route cannot preserve the requested aspect ratio")
			}
		}
	}
	if request.Output.Quality != "" && !operation.SupportsQuality {
		return unsupported("output.quality", "The selected Provider Route cannot preserve output quality")
	}
	if request.Output.DurationSeconds > 0 {
		return unsupported("output.duration_seconds", "Image Provider Routes cannot encode an output duration")
	}

	optionNames := make([]string, 0, len(request.ProviderOptions))
	for name := range request.ProviderOptions {
		optionNames = append(optionNames, name)
	}
	sort.Strings(optionNames)
	for _, name := range optionNames {
		rule, ok := operation.ProviderOptions[name]
		param := "provider_options." + name
		if !ok {
			return unsupported(param, "The selected Provider Route does not allow this provider option")
		}
		if !validOption(request.ProviderOptions[name], rule) {
			return unsupported(param, "The provider option has a value that this Provider Route cannot encode")
		}
	}
	return provider.LosslessCapability()
}

func unsupported(param, message string) provider.CapabilityDecision {
	return provider.UnsupportedCapability(param, message)
}

func normalizedRatio(value string) (string, bool) {
	leftText, rightText, found := strings.Cut(strings.TrimSpace(value), ":")
	if !found || strings.Contains(rightText, ":") {
		return "", false
	}
	left, leftErr := strconv.Atoi(leftText)
	right, rightErr := strconv.Atoi(rightText)
	if leftErr != nil || rightErr != nil || left < 1 || right < 1 {
		return "", false
	}
	return ratioForDimensions(left, right), true
}

func ratioForDimensions(width, height int) string {
	divisor := greatestCommonDivisor(width, height)
	return strconv.Itoa(width/divisor) + ":" + strconv.Itoa(height/divisor)
}

func greatestCommonDivisor(left, right int) int {
	for right != 0 {
		left, right = right, left%right
	}
	return left
}

func validOption(raw json.RawMessage, rule OptionRule) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return false
	}
	switch rule.Kind {
	case OptionString:
		_, ok := value.(string)
		return ok
	case OptionNumber:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		_, err := strconv.ParseFloat(number.String(), 64)
		return err == nil
	case OptionInteger:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		integer, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil {
			return false
		}
		if rule.HasMinimum && integer < rule.Minimum || rule.HasMaximum && integer > rule.Maximum {
			return false
		}
		return true
	default:
		return false
	}
}
