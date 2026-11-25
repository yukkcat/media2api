package unifiedasyncin

import (
	"context"
	"testing"

	generated "github.com/yukkcat/media2api/internal/generated/unifiedasync"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

func TestToCreateCommandFreezesUnifiedAsyncClientProtocolIdentity(t *testing.T) {
	t.Parallel()

	prompt := "a durable image"
	command, err := toCreateCommand(
		context.Background(),
		intake.AuthenticatedClient{},
		generated.CreateJobRequestObject{
			Body: &generated.CreateJobJSONRequestBody{
				Model: "image-pro", MediaKind: "image", Operation: "generate",
				Input: generated.MediaInput{Prompt: &prompt},
			},
		},
		nil,
		false,
	)
	if err != nil {
		t.Fatalf("toCreateCommand() error = %v", err)
	}
	want := intake.ClientProtocolIdentity{Protocol: "UNIFIED_ASYNC", AdapterRevision: "unified-async/v1"}
	if command.ClientProtocol != want {
		t.Fatalf("Client Protocol identity = %+v, want %+v", command.ClientProtocol, want)
	}
}

func TestToCreateCommandUnifiedAsyncImageBindsSharedContract(t *testing.T) {
	t.Parallel()

	prompt := "a durable image"
	negative := "blurry"
	quality := "standard"
	count, width, height := 2, 1536, 1024
	ratio := "3:2"
	command, err := toCreateCommand(
		context.Background(),
		intake.AuthenticatedClient{},
		generated.CreateJobRequestObject{
			Body: &generated.CreateJobJSONRequestBody{
				Model: "image-pro", MediaKind: "image", Operation: "generate",
				Input:  generated.MediaInput{Prompt: &prompt, NegativePrompt: &negative},
				Output: &generated.OutputOptions{Count: &count, Width: &width, Height: &height, AspectRatio: &ratio, Quality: &quality},
			},
		},
		nil,
		false,
	)
	if err != nil {
		t.Fatalf("toCreateCommand() error = %v", err)
	}
	if err := command.CanonicalRequest.BindImageContract("UNIFIED_ASYNC"); err != nil {
		t.Fatal(err)
	}
	contract := command.CanonicalRequest.ImageContract
	if contract == nil || contract.Kind != "image" || contract.Output.Count.Value == nil || *contract.Output.Count.Value != 2 {
		t.Fatalf("image contract = %+v", contract)
	}
	if contract.Output.Geometry == nil || contract.Output.Geometry.Pixels == nil || contract.Output.Geometry.AspectRatio == nil {
		t.Fatalf("geometry = %+v", contract.Output.Geometry)
	}
	if contract.Generation == nil || contract.Generation.NegativePrompt == nil || *contract.Generation.NegativePrompt != negative {
		t.Fatalf("generation = %+v", contract.Generation)
	}
	if command.CanonicalRequest.Kind != media.KindImage {
		t.Fatalf("canonical kind = %q", command.CanonicalRequest.Kind)
	}
}

func TestToCreateCommandUnifiedAsyncPreservesDeliveryIntent(t *testing.T) {
	t.Parallel()

	prompt := "a durable image"
	for _, test := range []struct {
		name     string
		delivery generated.OutputOptionsDelivery
		want     string
	}{
		{name: "url", delivery: generated.OutputOptionsDeliveryUrl, want: "URL"},
		{name: "base64", delivery: generated.OutputOptionsDeliveryBase64, want: "BASE64"},
	} {
		t.Run(test.name, func(t *testing.T) {
			delivery := test.delivery
			command, err := toCreateCommand(
				context.Background(),
				intake.AuthenticatedClient{},
				generated.CreateJobRequestObject{
					Body: &generated.CreateJobJSONRequestBody{
						Model:     "image-pro",
						MediaKind: "image",
						Operation: "generate",
						Input:     generated.MediaInput{Prompt: &prompt},
						Output:    &generated.OutputOptions{Delivery: &delivery},
					},
				},
				nil,
				false,
			)
			if err != nil {
				t.Fatalf("toCreateCommand() error = %v", err)
			}
			if command.CanonicalRequest.RequestedDelivery != test.want {
				t.Fatalf("requested delivery = %q, want %q", command.CanonicalRequest.RequestedDelivery, test.want)
			}
			if command.CanonicalRequest.ImageSemantics == nil || !command.CanonicalRequest.ImageSemantics.Delivery {
				t.Fatalf("image semantics = %+v, want delivery support", command.CanonicalRequest.ImageSemantics)
			}
		})
	}
}
