package provider

import (
	"encoding/base64"
	"testing"

	"github.com/oklog/ulid/v2"
)

func TestTransientOutputDescriptorValidation(t *testing.T) {
	valid := TransientOutputDescriptor{
		Position:  0,
		ID:        ulid.Make().String(),
		MediaType: "image/png",
		URL:       "https://cdn.example.test/image.png?signature=opaque",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid descriptor: %v", err)
	}
	inline := valid
	inline.URL = ""
	inline.Base64 = base64.StdEncoding.EncodeToString([]byte("image bytes"))
	if err := inline.Validate(); err != nil {
		t.Fatalf("valid inline descriptor: %v", err)
	}

	tests := []struct {
		name   string
		change func(*TransientOutputDescriptor)
	}{
		{name: "negative position", change: func(output *TransientOutputDescriptor) { output.Position = -1 }},
		{name: "invalid ID", change: func(output *TransientOutputDescriptor) { output.ID = "artifact-id" }},
		{name: "invalid media type", change: func(output *TransientOutputDescriptor) { output.MediaType = "application/json" }},
		{name: "invalid URL", change: func(output *TransientOutputDescriptor) { output.URL = "file:///tmp/image.png" }},
		{name: "missing source", change: func(output *TransientOutputDescriptor) { output.URL = "" }},
		{name: "ambiguous sources", change: func(output *TransientOutputDescriptor) { output.Base64 = inline.Base64 }},
		{name: "invalid Base64", change: func(output *TransientOutputDescriptor) { output.URL, output.Base64 = "", "invalid!" }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output := valid
			test.change(&output)
			if err := output.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
