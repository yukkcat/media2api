package pluginbridge

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/sdk/plugin"
)

func TestProviderImageCapabilityOptIn(t *testing.T) {
	snapshot := validExecutionSnapshot()
	if err := snapshot.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	for _, optIn := range []bool{false, true} {
		delegate := &scriptedProvider{manifest: validManifest()}
		if optIn {
			delegate.manifest.Capabilities = []string{plugin.CapabilityImageRequest}
		}
		bridge, err := New(delegate)
		if err != nil {
			t.Fatal(err)
		}
		decision := bridge.PlanSubmission(snapshot.Capability())
		if decision.IsLossless() != optIn {
			t.Fatalf("opt-in=%v decision=%+v", optIn, decision)
		}
		if !optIn {
			bridge.Submit(context.Background(), snapshot)
			if delegate.planCalls != 0 || delegate.submitCalls != 0 {
				t.Fatal("legacy delegate received IR")
			}
		} else {
			if delegate.lastPlan.Request.ImageContract == nil {
				t.Fatal("plugin did not receive IR")
			}
			*delegate.lastPlan.Request.ImageContract.Messages[0].Parts[0].Text = "mutated"
			if *snapshot.Request.ImageContract.Messages[0].Parts[0].Text != "draw a line" {
				t.Fatal("plugin mutated host IR")
			}
		}
	}
}

func TestClientImageCapabilitiesGuardDecodeAndRender(t *testing.T) {
	r := validExecutionSnapshot().Request
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	sdk, err := toPluginRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, optIn := range []bool{false, true} {
		delegate := &scriptedClient{manifest: clientManifest(plugin.PluginKindClient, plugin.LifecyclePublished), decoded: plugin.DecodedRequest{Request: sdk, ResponseMode: "sync"}, response: plugin.OutboundResponse{StatusCode: 200, Body: io.NopCloser(strings.NewReader("ok"))}}
		if optIn {
			delegate.manifest.Capabilities = append(delegate.manifest.Capabilities, plugin.CapabilityImageRequest, plugin.CapabilityImageResult)
		}
		bridge, err := NewClientWithConfig(delegate, ClientConfig{Protocol: "TEST", AdapterRevision: "client/v1"})
		if err != nil {
			t.Fatal(err)
		}
		_, err = bridge.DecodeCommand(context.Background(), validInbound())
		if (err == nil) != optIn {
			t.Fatalf("decode optIn=%v err=%v", optIn, err)
		}
		source := succeededClientJob()
		source.Result.ImageContract, err = source.Result.NormalizeImageResult()
		if err != nil {
			t.Fatal(err)
		}
		response, err := bridge.RenderJob(context.Background(), source, source.Artifacts, nil)
		if (err == nil) != optIn {
			t.Fatalf("render optIn=%v err=%v", optIn, err)
		}
		if !optIn && delegate.renderCalls != 0 {
			t.Fatal("legacy client rendered IR")
		}
		if optIn {
			defer func() {
				if err := response.Body.Close(); err != nil {
					t.Errorf("close test resource: %v", err)
				}
			}()
			if delegate.renderInput.Result.ImageContract == nil {
				t.Fatal("missing result IR")
			}
			delegate.renderInput.Result.ImageContract.Assets[0].MediaType = "image/jpeg"
			if source.Result.ImageContract.Assets[0].MediaType != "image/png" {
				t.Fatal("plugin mutated host result")
			}
		}
	}
}

func TestClientImageAdmissionUsesIRCount(t *testing.T) {
	r := validExecutionSnapshot().Request
	r.CountExplicit = true
	r.Output.Count = 3
	if err := r.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	sdk, err := toPluginRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	sdk.Output.Count = 1
	sdk.Prompt = "stale"
	admitted, err := toInternalClientRequest(sdk)
	if err != nil {
		t.Fatal(err)
	}
	if admitted.Output.Count != 3 || admitted.Prompt != "draw a line" {
		t.Fatalf("wrong admission: %+v", admitted)
	}
	*sdk.ImageContract.Messages[0].Parts[0].Text = "mutation"
	if admitted.Prompt != *admitted.ImageContract.Messages[0].Parts[0].Text {
		t.Fatal("shared mutable contract")
	}
}
