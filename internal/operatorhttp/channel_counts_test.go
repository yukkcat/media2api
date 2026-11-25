package operatorhttp

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestChannelModelCountsDistinguishZeroFromUnavailable(t *testing.T) {
	for _, count := range []*int64{nil, new(int64), func() *int64 { n := int64(47); return &n }()} {
		page := toChannelPage(controlplane.Page[controlplane.Channel]{Data: []controlplane.Channel{{ModelCount: count}}})
		encoded, err := json.Marshal(page.Data[0])
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		got, present := fields["model_count"]
		if count == nil {
			if present {
				t.Fatal("unavailable count was serialized")
			}
		} else if !present || got != float64(*count) {
			t.Fatalf("count=%v present=%t want=%d", got, present, *count)
		}
	}
}
