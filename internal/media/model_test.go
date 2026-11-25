package media

import "testing"

func TestRequestValidate(t *testing.T) {
	t.Parallel()

	valid := Request{
		RequestID:     "req_1",
		Kind:          KindImage,
		Operation:     OperationGenerate,
		PublicModelID: "image-pro",
		Prompt:        "a precise test fixture",
		Output: OutputOptions{
			Count: 1,
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	invalid := valid
	invalid.Kind = "audio"
	if err := invalid.Validate(); err == nil {
		t.Fatal("invalid media kind should be rejected")
	}

	invalid = valid
	invalid.Inputs = []ArtifactReference{{}}
	if err := invalid.Validate(); err == nil {
		t.Fatal("input without an Artifact ID should be rejected")
	}
}
