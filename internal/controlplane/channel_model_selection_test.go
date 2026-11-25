package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/clock"
	"github.com/yukkcat/media2api/internal/idgen"
)

type modelSelectionStoreStub func(context.Context, ChannelModelSelection) (ChannelRecord, error)

func (stub modelSelectionStoreStub) SaveChannelModelSelection(ctx context.Context, r ChannelModelSelection) (ChannelRecord, error) {
	return stub(ctx, r)
}

func TestChannelModelSelectionValidatesBeforeWriting(t *testing.T) {
	plugins, _ := NewPluginCatalog(nil)
	writes := 0
	manager, _ := NewChannelModelSelectionManager(modelSelectionStoreStub(func(_ context.Context, r ChannelModelSelection) (ChannelRecord, error) {
		writes++
		return ChannelRecord{}, nil
	}), idgen.NewULIDGenerator(clock.System{}), plugins, "m2a:{img:000}")
	valid := ChannelModelSelection{TenantID: "ten_" + testTenantULID, ChannelID: "chn_" + testFirstResourceULID, ExpectedVersion: 1, Add: []string{"upstream/model@latest"}, Actor: "operator-test"}
	for name, mutate := range map[string]func(*ChannelModelSelection){
		"bad tenant":         func(r *ChannelModelSelection) { r.TenantID = "other" },
		"empty delta":        func(r *ChannelModelSelection) { r.Add = nil },
		"duplicate":          func(r *ChannelModelSelection) { r.Add = []string{"a", " a "} },
		"long ID":            func(r *ChannelModelSelection) { r.Add = []string{strings.Repeat("a", 257)} },
		"control":            func(r *ChannelModelSelection) { r.Add = []string{"a\nb"} },
		"batch limit":        func(r *ChannelModelSelection) { r.Add = make([]string, 501) },
		"wrong removal kind": func(r *ChannelModelSelection) { r.RemoveRevisionIDs = []string{"pm_" + testFirstResourceULID} },
		"missing version":    func(r *ChannelModelSelection) { r.ExpectedVersion = 0 },
		"missing actor":      func(r *ChannelModelSelection) { r.Actor = "" },
		"duplicate mapping": func(r *ChannelModelSelection) {
			r.Mappings = []ChannelModelMapping{{PublicID: "upstream/model@latest", UpstreamModelID: "other"}}
		},
		"empty upstream": func(r *ChannelModelSelection) {
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: " "}}
		},
		"control upstream": func(r *ChannelModelSelection) {
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: "a\nb"}}
		},
		"wrong mapping revision": func(r *ChannelModelSelection) {
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: "other", ExpectedRevisionID: "pm_" + testFirstResourceULID}}
		},
		"mapping batch limit": func(r *ChannelModelSelection) { r.Mappings = make([]ChannelModelMapping, 500) },
		"negative priority": func(r *ChannelModelSelection) {
			value := -1
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: "model", Priority: &value}}
		},
		"zero weight": func(r *ChannelModelSelection) {
			value := 0
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: "model", Weight: &value}}
		},
		"negative route weight": func(r *ChannelModelSelection) {
			value := -1
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: "model", Weight: &value}}
		},
		"large route weight": func(r *ChannelModelSelection) {
			value := 1_000_001
			r.Mappings = []ChannelModelMapping{{PublicID: "alias", UpstreamModelID: "model", Weight: &value}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := valid
			mutate(&r)
			if _, err := manager.SaveChannelModelSelection(context.Background(), r); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	if writes != 0 {
		t.Fatal("invalid request reached store")
	}
	if _, err := manager.SaveChannelModelSelection(context.Background(), valid); err != nil || writes != 1 {
		t.Fatalf("valid save: writes=%d err=%v", writes, err)
	}
}

func TestChannelModelSelectionNormalizesExplicitMappings(t *testing.T) {
	plugins, _ := NewPluginCatalog(nil)
	priority, weight := 0, 7
	manager, _ := NewChannelModelSelectionManager(modelSelectionStoreStub(func(_ context.Context, r ChannelModelSelection) (ChannelRecord, error) {
		if len(r.Mappings) != 1 || r.Mappings[0].PublicID != "studio-image" || r.Mappings[0].UpstreamModelID != "vendor/model-v2" || r.Mappings[0].ExpectedRevisionID != testFirstResourceULID || r.Mappings[0].Priority == nil || *r.Mappings[0].Priority != priority || r.Mappings[0].Weight == nil || *r.Mappings[0].Weight != weight {
			t.Fatalf("mappings=%+v", r.Mappings)
		}
		return ChannelRecord{}, nil
	}), idgen.NewULIDGenerator(clock.System{}), plugins, "m2a:{img:000}")
	_, err := manager.SaveChannelModelSelection(context.Background(), ChannelModelSelection{TenantID: "ten_" + testTenantULID, ChannelID: "chn_" + testFirstResourceULID, ExpectedVersion: 1, Actor: "test", Mappings: []ChannelModelMapping{{PublicID: " studio-image ", UpstreamModelID: " vendor/model-v2 ", ExpectedRevisionID: "mr_" + testFirstResourceULID, Priority: &priority, Weight: &weight}}})
	if err != nil {
		t.Fatal(err)
	}
}
