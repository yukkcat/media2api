package channelpolicy

import "testing"

func TestEffectiveCountNativePassesThrough(t *testing.T) {
	if got := EffectiveCount(0, 1, 100, Media{CountMode: "NATIVE"}); got != 0 {
		t.Fatalf("native default rewrite = %d, want 0", got)
	}
	if got := EffectiveCount(120, 1, 100, Media{CountMode: "NATIVE"}); got != 120 {
		t.Fatalf("native maximum rewrite = %d, want 120", got)
	}
}

func TestEffectiveCountLocalModeCapsAtChannelLimit(t *testing.T) {
	if got := EffectiveCount(0, 0, 0, Media{CountMode: "LOCAL", LocalCountLimit: 10}); got != 1 {
		t.Fatalf("missing count and defaults = %d, want 1", got)
	}
	if got := EffectiveCount(20, 1, 100, Media{CountMode: "LOCAL", LocalCountLimit: 10}); got != 10 {
		t.Fatalf("local count = %d, want 10", got)
	}
	if got := EffectiveCount(4, 1, 100, Media{CountMode: "LOCAL", LocalCountLimit: 10}); got != 4 {
		t.Fatalf("local count below cap = %d, want 4", got)
	}
}

func TestResolveMediaFreezesSystemImageCountLimits(t *testing.T) {
	defaults := Media{CountMode: "LOCAL", LocalCountLimit: 6, DefaultCount: 2, MaxCount: 8}
	resolved := ResolveMedia(defaults, Media{}, "URL", "URL", "")
	if resolved.DefaultCount != 2 || resolved.MaxCount != 8 || resolved.LocalCountLimit != 6 {
		t.Fatalf("resolved image count policy = %+v", resolved)
	}
}

func TestResolveMediaChannelOverridesImageCountDefaults(t *testing.T) {
	defaults := Media{CountMode: "LOCAL", LocalCountLimit: 10, DefaultCount: 1, MaxCount: 100}
	channel := Media{CountMode: "LOCAL", DefaultImageCount: 3, MaxImageCount: 8, LocalCountLimit: 5}
	resolved := ResolveMedia(defaults, channel, "", "URL", "")
	if resolved.DefaultCount != 3 || resolved.MaxCount != 8 || resolved.LocalCountLimit != 5 {
		t.Fatalf("resolved channel image count policy = %+v", resolved)
	}
}
