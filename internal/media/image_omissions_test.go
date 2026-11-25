package media

import "testing"

func TestImageTargetEvidenceRequiresExactFrozenIdentity(t *testing.T) {
	for _, test := range []struct {
		name, protocol, adapter, template, codec, evidenceAdapter, evidenceTemplate string
		want                                                                        bool
	}{
		{"template", "CUSTOM", "custom-json/v1", "custom/v1", ImageCodecRevision, "", "custom/v1", true},
		{"code", "CUSTOM", "plugin/seedream-images/1.0.0", "", ImageCodecRevision, "plugin/seedream-images/1.0.0", "", true},
		{"other adapter", "CUSTOM", "plugin/grok-images/1.0.0", "", ImageCodecRevision, "plugin/seedream-images/1.0.0", "", false},
		{"other version", "CUSTOM", "plugin/seedream-images/2.0.0", "", ImageCodecRevision, "plugin/seedream-images/1.0.0", "", false},
		{"both identities", "CUSTOM", "plugin/seedream-images/1.0.0", "custom/v1", ImageCodecRevision, "plugin/seedream-images/1.0.0", "custom/v1", false},
		{"native adapter", "OPENAI", "plugin/seedream-images/1.0.0", "", ImageCodecRevision, "plugin/seedream-images/1.0.0", "", false},
		{"missing evidence", "CUSTOM", "plugin/seedream-images/1.0.0", "", ImageCodecRevision, "", "", false},
		{"old codec", "CUSTOM", "plugin/seedream-images/1.0.0", "", "image-codecs/0.2.0", "plugin/seedream-images/1.0.0", "", false},
		{"untrusted identity", "CUSTOM", "custom-json/v1", "", ImageCodecRevision, "custom-json/v1", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			e := ImageTargetEvidence{CodecRevision: ImageCodecRevision, AdapterRevision: test.evidenceAdapter, TemplateRevision: test.evidenceTemplate}
			if got := e.MatchesRoute(test.protocol, test.adapter, test.template, test.codec); got != test.want {
				t.Fatalf("matches = %v, want %v", got, test.want)
			}
		})
	}
}
