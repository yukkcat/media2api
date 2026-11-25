package retrypolicy

import "testing"

func TestDefaultPolicyAndStatusMatching(t *testing.T) {
	policy := Default()
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if policy.StatusCodes != "100-199,300-399,401-407,409-499,500-503,505-523,525-599" {
		t.Fatalf("default status codes = %q", policy.StatusCodes)
	}
	for status, want := range map[int]bool{
		100: true, 199: true, 200: false, 299: false, 300: true, 399: true,
		400: false, 401: true, 407: true, 408: false, 409: true, 429: true, 499: true,
		500: true, 503: true, 504: false, 505: true, 523: true, 524: false, 525: true, 599: true,
	} {
		if got := policy.Matches(status); got != want {
			t.Errorf("Matches(%d) = %t, want %t", status, got, want)
		}
	}
	policy.Enabled = false
	if policy.Matches(429) {
		t.Fatal("disabled retry policy matched a status code")
	}
}

func TestPolicyValidation(t *testing.T) {
	for _, test := range []struct {
		name   string
		policy Policy
		valid  bool
	}{
		{name: "single code", policy: Policy{StatusCodes: "429", MaxRetries: 1}, valid: true},
		{name: "empty disables status based retries", policy: Policy{MaxRetries: 1}, valid: true},
		{name: "invalid code", policy: Policy{StatusCodes: "99", MaxRetries: 1}},
		{name: "descending range", policy: Policy{StatusCodes: "500-400", MaxRetries: 1}},
		{name: "invalid segment", policy: Policy{StatusCodes: "429,,500", MaxRetries: 1}},
		{name: "too many retries", policy: Policy{StatusCodes: "429", MaxRetries: MaxRetries + 1}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.policy.Validate()
			if (err == nil) != test.valid {
				t.Fatalf("Validate() error = %v, valid = %t", err, test.valid)
			}
		})
	}
}
