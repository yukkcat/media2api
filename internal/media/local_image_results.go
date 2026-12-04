package media

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strings"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// CombineLocalImageResults composes verified unit results in execution order.
// A native response, provider ID or projection from one call cannot describe
// the whole job. Keep those in the individual attempts instead.
func CombineLocalImageResults(parts []Result) (Result, error) {
	if len(parts) < 2 {
		return Result{}, fmt.Errorf("multi-image completion requires at least two units")
	}
	c := &ic.Result{SchemaVersion: ic.ResultVersion, Kind: "image", Outcome: "complete"}
	out := Result{ImageContract: c}
	var tokenInputKnown, tokenOutputKnown, tokenTotalKnown = true, true, true
	var tokenInput, tokenOutput, tokenTotal int64
	type vendorData struct {
		Data []json.RawMessage `json:"data"`
	}
	type extensionKey struct{ namespace, version string }
	vendorMetadata := map[extensionKey][]json.RawMessage{}
	var extensionOrder []extensionKey
	totalFinals := 0
	for i, part := range parts {
		unit := part.ImageContract
		if unit == nil {
			var err error
			unit, err = part.NormalizeImageResult()
			if err != nil {
				return Result{}, fmt.Errorf("normalize image unit %d: %w", i+1, err)
			}
		}
		if unit.Outcome != "complete" && unit.Outcome != "partial" {
			return Result{}, fmt.Errorf("missing verified image unit %d", i+1)
		}
		finals := 0
		for j, group := range unit.Groups {
			group.ID = fmt.Sprintf("unit-%d-group-%d", i+1, j+1)
			c.Groups = append(c.Groups, group)
			for _, p := range group.Parts {
				if p.Type == "image" && p.Role == "final" {
					finals++
				}
			}
		}
		if finals < 1 {
			return Result{}, fmt.Errorf("image unit %d returned %d final images", i+1, finals)
		}
		if unit.Outcome == "partial" {
			c.Outcome = "partial"
		}
		c.Assets = append(c.Assets, unit.Assets...)
		c.Issues = append(c.Issues, unit.Issues...)
		for _, m := range unit.Usage {
			found := slices.IndexFunc(c.Usage, func(v ic.Measurement) bool {
				return v.Unit == m.Unit && v.Direction == m.Direction && v.Source == m.Source
			})
			if found < 0 {
				c.Usage = append(c.Usage, m)
			} else {
				sum, err := sumImageMeasurements(c.Usage[found].Quantity, m.Quantity)
				if err != nil {
					return Result{}, err
				}
				c.Usage[found].Quantity = sum
			}
		}
		// Built-in vendor result extensions store per-image metadata in data[].
		// Top-level fields (including task IDs and usage) belong to a single call.
		for _, ext := range unit.Extensions {
			if !strings.HasPrefix(ext.Namespace, "media2api.") || !strings.HasSuffix(ext.Namespace, ".result") {
				continue
			}
			var v vendorData
			if err := json.Unmarshal(ext.Value, &v); err != nil || len(v.Data) != finals {
				continue
			}
			key := extensionKey{ext.Namespace, ext.Version}
			if _, exists := vendorMetadata[key]; !exists {
				vendorMetadata[key] = make([]json.RawMessage, totalFinals)
				extensionOrder = append(extensionOrder, key)
			}
			vendorMetadata[key] = append(vendorMetadata[key], v.Data...)
		}
		totalFinals += finals
		for _, key := range extensionOrder {
			for len(vendorMetadata[key]) < totalFinals {
				vendorMetadata[key] = append(vendorMetadata[key], nil)
			}
		}
		out.Artifacts = append(out.Artifacts, part.Artifacts...)
		if part.TokenUsage == nil || part.TokenUsage.InputTokens == nil {
			tokenInputKnown = false
		} else if tokenInput > math.MaxInt64-*part.TokenUsage.InputTokens {
			return Result{}, fmt.Errorf("invalid aggregate input token usage")
		} else {
			tokenInput += *part.TokenUsage.InputTokens
		}
		if part.TokenUsage == nil || part.TokenUsage.OutputTokens == nil {
			tokenOutputKnown = false
		} else if tokenOutput > math.MaxInt64-*part.TokenUsage.OutputTokens {
			return Result{}, fmt.Errorf("invalid aggregate output token usage")
		} else {
			tokenOutput += *part.TokenUsage.OutputTokens
		}
		if part.TokenUsage == nil || part.TokenUsage.TotalTokens == nil {
			tokenTotalKnown = false
		} else if tokenTotal > math.MaxInt64-*part.TokenUsage.TotalTokens {
			return Result{}, fmt.Errorf("invalid aggregate total token usage")
		} else {
			tokenTotal += *part.TokenUsage.TotalTokens
		}
		for _, w := range part.Warnings {
			if !slices.Contains(out.Warnings, w) {
				out.Warnings = append(out.Warnings, w)
			}
		}
		add := func(a *int64, b int64) bool {
			if b < 0 || *a > math.MaxInt64-b {
				return false
			}
			*a += b
			return true
		}
		if !add(&out.Usage.InputUnits, part.Usage.InputUnits) || !add(&out.Usage.OutputUnits, part.Usage.OutputUnits) {
			return Result{}, fmt.Errorf("invalid aggregate image usage")
		}
		for _, m := range part.UsageMeasurements {
			pos := slices.IndexFunc(out.UsageMeasurements, func(v UsageMeasurement) bool { return v.Unit == m.Unit })
			if pos < 0 {
				if err := m.Validate(); err != nil {
					return Result{}, err
				}
				out.UsageMeasurements = append(out.UsageMeasurements, m)
			} else if !add(&out.UsageMeasurements[pos].Quantity, m.Quantity) {
				return Result{}, fmt.Errorf("invalid aggregate measurement for %s", m.Unit)
			}
		}
	}
	if tokenInputKnown || tokenOutputKnown || tokenTotalKnown {
		out.TokenUsage = &TokenUsage{}
		if tokenInputKnown {
			out.TokenUsage.InputTokens = &tokenInput
		}
		if tokenOutputKnown {
			out.TokenUsage.OutputTokens = &tokenOutput
		}
		if tokenTotalKnown {
			out.TokenUsage.TotalTokens = &tokenTotal
		}
	}
	for _, key := range extensionOrder {
		raw, err := json.Marshal(vendorData{Data: vendorMetadata[key]})
		if err != nil {
			return Result{}, err
		}
		c.Extensions = append(c.Extensions, ic.Extension{Namespace: key.namespace, Version: key.version, Value: raw})
	}
	if err := ValidateImageResult(*c); err != nil {
		return Result{}, err
	}
	return out, nil
}

func sumImageMeasurements(a, b string) (string, error) {
	left, ok1 := new(big.Rat).SetString(a)
	right, ok2 := new(big.Rat).SetString(b)
	if !ok1 || !ok2 {
		return "", fmt.Errorf("invalid image usage measurement")
	}
	_, af, _ := strings.Cut(a, ".")
	_, bf, _ := strings.Cut(b, ".")
	return left.Add(left, right).FloatString(max(len(af), len(bf))), nil
}
