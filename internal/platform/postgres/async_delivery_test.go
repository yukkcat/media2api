package postgres

import (
	"encoding/json"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func TestAsyncArtifactProjection(t *testing.T) {
	for _, tc := range []struct {
		name, status, kind, setting, create string
		query, want                         jobcontrol.Projection
	}{
		{"creation requests base64", "SUCCEEDED", "image", "REQUEST", "BASE64", "", "base64"},
		{"no query uses default", "SUCCEEDED", "image", "DEFAULT_BASE64", "", "", "base64"},
		{"query overrides default", "SUCCEEDED", "image", "DEFAULT_URL", "", "base64", "base64"},
		{"force URL blocks a byte read", "SUCCEEDED", "image", "FORCE_URL", "BASE64", "base64", "url"},
		{"force base64 overrides URL query", "SUCCEEDED", "image", "FORCE_BASE64", "URL", "url", "base64"},
		{"metadata remains metadata", "SUCCEEDED", "image", "FORCE_BASE64", "", "metadata", "metadata"},
		{"nonimage unchanged", "SUCCEEDED", "video", "FORCE_BASE64", "", "", "url"},
		{"unfinished unchanged", "RUNNING", "image", "FORCE_BASE64", "", "", "url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := channelpolicy.ResolveMedia(channelpolicy.Media{}, channelpolicy.Media{ResponseFormatMode: "LOCAL", Delivery: tc.setting}, tc.create, "URL", "")
			snapshot, err := json.Marshal(channelpolicy.Policy{Media: policy})
			if err != nil {
				t.Fatal(err)
			}
			row := postgresdb.GetClientJobRow{ClientProtocol: "UNIFIED_ASYNC", Status: tc.status, ProcessingPolicySnapshot: snapshot, CanonicalRequest: []byte(`{"kind":"` + tc.kind + `"}`)}
			if got, err := clientArtifactProjection(row, tc.query); err != nil || got != tc.want {
				t.Fatalf("projection = %q, err = %v; want %q", got, err, tc.want)
			}
		})
	}
}
