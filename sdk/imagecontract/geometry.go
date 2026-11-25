package imagecontract

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
)

// GeometryRulesJSON is the versioned platform convention, also displayed by
// the console. These preferred dimensions are not a vendor capability list.
//
//go:embed geometry-rules.json
var geometryRulesJSON []byte

type geometryRules struct {
	Profile           string `json:"profile"`
	Version           string `json:"version"`
	DefaultRatio      string `json:"default_ratio"`
	DefaultResolution string `json:"default_resolution"`
	Ratios            []struct {
		Value  string `json:"value"`
		Width  int64  `json:"width"`
		Height int64  `json:"height"`
	} `json:"ratios"`
	Resolutions []struct {
		Value       string `json:"value"`
		Numerator   int64  `json:"numerator"`
		Denominator int64  `json:"denominator"`
	} `json:"resolutions"`
}

var platformGeometry = func() geometryRules {
	var rules geometryRules
	if err := json.Unmarshal(geometryRulesJSON, &rules); err != nil {
		panic(err)
	}
	return rules
}()

func GeometryProfileValue(value string) *ProfileValue {
	return &ProfileValue{Profile: platformGeometry.Profile, Version: platformGeometry.Version, Value: value}
}

func IsPlatformGeometry(g *Geometry) bool {
	return g != nil && ((g.RatioLabel != nil && g.RatioLabel.Profile == platformGeometry.Profile) ||
		(g.Resolution != nil && g.Resolution.Profile == platformGeometry.Profile))
}

// ApproximateGeometry selects the closest ratio by relative ratio distance,
// then the closest resolution by relative pixel area. Ties use table order
// (lower resolution first). OriginalPixels is a source hint, not an exact
// completion constraint. No model names participate in this calculation.
func ApproximateGeometry(p Pixels) (*Geometry, error) {
	if p.Width <= 0 || p.Height <= 0 || p.Width > 2147483647 || p.Height > 2147483647 {
		return nil, fmt.Errorf("dimensions must be positive 32-bit integers")
	}
	ratio, best := 0, math.Inf(1)
	for i, r := range platformGeometry.Ratios {
		distance := math.Abs(math.Log((float64(p.Width) / float64(p.Height)) / (float64(r.Width) / float64(r.Height))))
		if distance < best-1e-12 {
			ratio, best = i, distance
		}
	}
	r := platformGeometry.Ratios[ratio]
	tier, best := 0, math.Inf(1)
	for i, s := range platformGeometry.Resolutions {
		scale := float64(s.Numerator) / float64(s.Denominator)
		distance := math.Abs(math.Log((float64(p.Width) * float64(p.Height)) / (float64(r.Width) * float64(r.Height) * scale * scale)))
		if distance < best-1e-12 {
			tier, best = i, distance
		}
	}
	return &Geometry{Mode: "constrained", OriginalPixels: &p, RatioLabel: GeometryProfileValue(r.Value), Resolution: GeometryProfileValue(platformGeometry.Resolutions[tier].Value)}, nil
}

// PreferredGeometryPixels resolves an approximate profile, defaulting only
// when the destination requires pixels. It does not fill omitted source fields.
func PreferredGeometryPixels(g *Geometry) (Pixels, error) {
	if !IsPlatformGeometry(g) {
		return Pixels{}, fmt.Errorf("unknown platform geometry profile")
	}
	ratio, tier := platformGeometry.DefaultRatio, platformGeometry.DefaultResolution
	for _, v := range []*ProfileValue{g.RatioLabel, g.Resolution} {
		if v != nil && (v.Profile != platformGeometry.Profile || v.Version != platformGeometry.Version) {
			return Pixels{}, fmt.Errorf("unknown geometry profile or version")
		}
	}
	if g.RatioLabel != nil {
		ratio = g.RatioLabel.Value
	}
	if g.Resolution != nil {
		tier = g.Resolution.Value
	}
	for _, r := range platformGeometry.Ratios {
		if r.Value != ratio {
			continue
		}
		for _, s := range platformGeometry.Resolutions {
			if s.Value == tier {
				return Pixels{Width: r.Width * s.Numerator / s.Denominator, Height: r.Height * s.Numerator / s.Denominator}, nil
			}
		}
	}
	return Pixels{}, fmt.Errorf("unknown platform ratio or resolution")
}

func validatePlatformGeometry(g *Geometry) error {
	if g == nil {
		return nil
	}
	if !IsPlatformGeometry(g) {
		if g.OriginalPixels != nil {
			return invalid("/output/geometry/original_pixels", "original pixels require platform approximate geometry")
		}
		return nil
	}
	if g.Pixels != nil || g.AspectRatio != nil {
		return invalid("/output/geometry", "approximate presets cannot also require exact dimensions or ratio")
	}
	if _, err := PreferredGeometryPixels(g); err != nil {
		return invalid("/output/geometry", err.Error())
	}
	if g.OriginalPixels != nil {
		expected, err := ApproximateGeometry(*g.OriginalPixels)
		if err != nil || g.RatioLabel == nil || g.Resolution == nil || *g.RatioLabel != *expected.RatioLabel || *g.Resolution != *expected.Resolution {
			return invalid("/output/geometry/original_pixels", "original pixels disagree with normalized ratio or resolution")
		}
	}
	return nil
}
