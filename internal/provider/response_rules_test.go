package provider

import "testing"

func TestResponseRulesValidationAndClassification(t *testing.T) {
	for _, r := range []ResponseRules{
		{Mode: "custom", SuccessCodes: "200-299", FailureCodes: "400-599"},
		{Mode: "plugin"}, {},
		{Mode: "custom", SuccessCodes: "200, 201, 299, 500", FailureCodes: "400-499,501-599"},
	} {
		if err := r.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []ResponseRules{
		{Mode: "custom", SuccessCodes: "200-299", FailureCodes: "299-599"},
		{Mode: "custom", SuccessCodes: "100", FailureCodes: "500"},
		{Mode: "custom", SuccessCodes: "200-", FailureCodes: "500"},
		{Mode: "custom", SuccessCodes: "299-200", FailureCodes: "500"},
		{Mode: "custom", SuccessCodes: "200", FailureCodes: "600"},
		{Mode: "custom", SuccessCodes: "200,", FailureCodes: "500"},
		{Mode: "custom", SuccessCodes: "", FailureCodes: "500"},
		{Mode: "plugin", SuccessCodes: "200"}, {Mode: "invalid"},
	} {
		if r.Validate() == nil {
			t.Fatalf("accepted invalid rule: %+v", r)
		}
	}
	r := ResponseRules{Mode: "custom", SuccessCodes: "201,500", FailureCodes: "200,400-499"}
	for _, c := range []struct {
		code              int
		success, override bool
	}{{201, true, true}, {500, true, true}, {200, false, true}, {429, false, true}, {202, false, false}, {503, false, false}} {
		success, override := r.Classify(c.code)
		if success != c.success || override != c.override {
			t.Fatalf("code %d: %v %v", c.code, success, override)
		}
	}
}
