package channelpolicy

import "testing"

func TestErrorsValidation(t *testing.T) {
	if err := (Errors{}).Validate(); err != nil {
		t.Fatalf("empty error policy: %v", err)
	}
	for _, test := range []struct {
		name  string
		rule  ErrorRule
		valid bool
	}{
		{name: "status rule", rule: ErrorRule{Enabled: true, UpstreamStatus: "429", PublicStatus: 503, PublicMessage: "busy"}, valid: true},
		{name: "missing matcher", rule: ErrorRule{Enabled: true, PublicStatus: 503, PublicMessage: "busy"}},
		{name: "invalid public status", rule: ErrorRule{Enabled: true, UpstreamStatus: "429", PublicStatus: 399, PublicMessage: "busy"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (Errors{Rules: []ErrorRule{test.rule}}).Validate()
			if (err == nil) != test.valid {
				t.Fatalf("Validate() error = %v, want valid = %t", err, test.valid)
			}
		})
	}
}
