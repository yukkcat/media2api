package media

import (
	"fmt"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

// PartialOutputPolicy controls delivery when the upstream returns fewer
// images than requested. It is an output contract, independent of money.
type PartialOutputPolicy string

const (
	PartialRequireAll     PartialOutputPolicy = "REQUIRE_ALL"
	PartialAllowAvailable PartialOutputPolicy = "ALLOW_AVAILABLE"
)

func (policy PartialOutputPolicy) Valid() bool {
	return policy == PartialRequireAll || policy == PartialAllowAvailable
}

// ValidateImageCount compares final images with projected caller intent.
// Candidate counts, preview frames and auxiliary images are not final images.
func ValidateImageCount(wanted ic.Count, actual int) error {
	if actual < 0 {
		return fmt.Errorf("final image count cannot be negative")
	}
	switch wanted.Mode {
	case "auto":
		if wanted.Value != nil {
			return fmt.Errorf("automatic image count cannot specify a value")
		}
	case "exact", "at_most":
		if wanted.Value == nil || *wanted.Value < 1 {
			return fmt.Errorf("constrained image count requires a positive value")
		}
		if wanted.Mode == "exact" && actual != *wanted.Value {
			return fmt.Errorf("provider returned %d final images; request requires %d", actual, *wanted.Value)
		}
		if wanted.Mode == "at_most" && actual > *wanted.Value {
			return fmt.Errorf("provider exceeded requested final image count")
		}
	default:
		return fmt.Errorf("unsupported image count mode %q", wanted.Mode)
	}
	return nil
}
