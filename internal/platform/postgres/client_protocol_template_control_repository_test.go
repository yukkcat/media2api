package postgres

import (
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

func TestNewClientProtocolTemplateControlRepositoryRequiresPool(t *testing.T) {
	t.Parallel()
	if _, err := NewClientProtocolTemplateControlRepository(nil); err == nil {
		t.Fatal("NewClientProtocolTemplateControlRepository(nil) accepted a nil pool")
	}
}

func TestCanonicalClientProtocolTemplateValidationRejectsMetadataDrift(t *testing.T) {
	t.Parallel()
	template := testClientRepositoryTemplate(t, "client-images-v1")
	definition, err := template.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := template.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	base := controlplane.ClientProtocolTemplateValidation{
		Revision: template.Revision(), Protocol: customin.Protocol, AdapterRevision: customin.AdapterRevision,
		Definition: definition, Checksum: checksum[:],
	}
	if _, err := canonicalClientProtocolTemplateValidation(base); err != nil {
		t.Fatalf("canonical validation error = %v", err)
	}
	for name, mutate := range map[string]func(*controlplane.ClientProtocolTemplateValidation){
		"revision": func(value *controlplane.ClientProtocolTemplateValidation) { value.Revision = "other-v1" },
		"protocol": func(value *controlplane.ClientProtocolTemplateValidation) { value.Protocol = "OPENAI" },
		"adapter": func(value *controlplane.ClientProtocolTemplateValidation) {
			value.AdapterRevision = "custom-client-json/v2"
		},
		"checksum": func(value *controlplane.ClientProtocolTemplateValidation) {
			value.Checksum = make([]byte, len(checksum))
		},
	} {
		name, mutate := name, mutate
		t.Run(name, func(t *testing.T) {
			value := base
			mutate(&value)
			if _, err := canonicalClientProtocolTemplateValidation(value); !errors.Is(err, controlplane.ErrInvalidArgument) {
				t.Fatalf("canonical validation error = %v, want ErrInvalidArgument", err)
			}
		})
	}
}
