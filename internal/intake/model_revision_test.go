package intake

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestValidateEffectiveRequestProviderOptionAllowlist(t *testing.T) {
	t.Parallel()

	request := media.Request{
		Kind:          media.KindImage,
		Operation:     media.OperationGenerate,
		PublicModelID: "image-pro",
		Output:        media.OutputOptions{Count: 1},
		ProviderOptions: map[string]json.RawMessage{
			"output_format": json.RawMessage(`"png"`),
		},
	}
	base := Capabilities{
		MediaKind:  media.KindImage,
		Operations: []media.Operation{media.OperationGenerate},
		MaxOutputs: 1,
	}

	t.Run("empty list delegates to selected Provider Route", func(t *testing.T) {
		if err := ValidateEffectiveRequest(request, base); err != nil {
			t.Fatalf("ValidateEffectiveRequest() error = %v", err)
		}
	})

	t.Run("non-empty list restricts Public Model options", func(t *testing.T) {
		capabilities := base
		capabilities.AllowedProviderOptions = []string{"seed"}
		err := ValidateEffectiveRequest(request, capabilities)
		var violation *fieldViolation
		if !errors.As(err, &violation) || violation.param != "provider_options.output_format" {
			t.Fatalf("ValidateEffectiveRequest() error = %v, want output_format allowlist violation", err)
		}
	})
}
