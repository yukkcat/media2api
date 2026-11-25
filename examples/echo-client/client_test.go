package echo

import (
	"context"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
	"github.com/yukkcat/media2api/sdk/plugin/conformance"
)

func TestClientConforms(t *testing.T) {
	fixture := conformance.ClientFixture{
		Inbound: plugin.InboundRequest{
			Method: "POST", Path: "/images", ContentType: "application/json",
			Body: strings.NewReader(`{"model":"echo","prompt":"a test image","count":1}`),
		},
		Render: plugin.RenderInput{
			JobID: "job-1", Status: "completed",
			Result: &media.Result{Artifacts: []media.Artifact{{ArtifactID: "artifact-1", MediaType: "image/png"}}},
		},
	}
	report, err := conformance.RunClient(context.Background(), New(), fixture)
	if err != nil {
		t.Fatal(err)
	}
	if report.Decoded.Request.PublicModelID != "echo" {
		t.Fatalf("decoded model = %q", report.Decoded.Request.PublicModelID)
	}
	body, err := conformance.ReadBoundedResponse(report.Response, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"artifact-1"`) {
		t.Fatalf("response does not contain artifact identity: %s", body)
	}
}

func TestClientRejectsWrongMethod(t *testing.T) {
	_, err := New().Decode(context.Background(), plugin.InboundRequest{
		Method: "GET", Path: "/images", Body: strings.NewReader(`{}`),
	})
	if err == nil {
		t.Fatal("GET request was accepted")
	}
}
