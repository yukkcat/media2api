package imagecontract

import "testing"

func TestApproximateGeometryConvention(t *testing.T) {
	for _, tc := range []struct {
		width, height int64
		ratio, tier   string
	}{
		{1536, 1024, "3:2", "1K"}, {3072, 2048, "3:2", "2K"},
		{1024, 1536, "2:3", "1K"}, {1200, 800, "3:2", "1K"},
		{1264, 848, "3:2", "1K"}, {4096, 4096, "1:1", "4K"},
		{512, 512, "1:1", "512"}, {1024, 2048, "9:16", "1K"},
		{1536, 768, "16:9", "1K"}, {1536, 1152, "4:3", "1K"},
		{1, 1, "1:1", "512"}, {2147483647, 2147483647, "1:1", "4K"},
		// A taller 16:9 approximation still selects its nearest area tier.
		{2048, 1024, "16:9", "1K"},
	} {
		g, err := ApproximateGeometry(Pixels{tc.width, tc.height})
		if err != nil {
			t.Fatal(err)
		}
		if g.RatioLabel.Value != tc.ratio || g.Resolution.Value != tc.tier || g.Pixels != nil {
			t.Errorf("%dx%d: got %s + %s, want %s + %s", tc.width, tc.height, g.RatioLabel.Value, g.Resolution.Value, tc.ratio, tc.tier)
		}
		if err := validatePlatformGeometry(g); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []Pixels{{0, 1}, {-1, 1}, {2147483648, 1}} {
		if _, err := ApproximateGeometry(p); err == nil {
			t.Fatalf("accepted invalid size %+v", p)
		}
	}
}

func TestGeometryTableRoundTripsAndValidation(t *testing.T) {
	for _, ratio := range platformGeometry.Ratios {
		for _, tier := range platformGeometry.Resolutions {
			g := &Geometry{Mode: "constrained", RatioLabel: GeometryProfileValue(ratio.Value), Resolution: GeometryProfileValue(tier.Value)}
			pixels, err := PreferredGeometryPixels(g)
			if err != nil {
				t.Fatal(err)
			}
			got, err := ApproximateGeometry(pixels)
			if err != nil || *got.RatioLabel != *g.RatioLabel || *got.Resolution != *g.Resolution {
				t.Fatalf("nonreversible table entry: %+v %+v %v", g, got, err)
			}
		}
	}
	for _, mutate := range []func(*Geometry){
		func(g *Geometry) { g.RatioLabel.Version = "unknown" },
		func(g *Geometry) { g.Resolution.Profile = "other" },
		func(g *Geometry) { g.Resolution.Value = "8K" },
		func(g *Geometry) { g.OriginalPixels.Width = 1024 },
		func(g *Geometry) { g.Pixels = &Pixels{1536, 1024} },
		func(g *Geometry) { g.AspectRatio = &Ratio{3, 2} },
	} {
		g, _ := ApproximateGeometry(Pixels{1536, 1024})
		mutate(g)
		if err := validatePlatformGeometry(g); err == nil {
			t.Fatalf("inconsistent geometry accepted: %+v", g)
		}
	}
}
