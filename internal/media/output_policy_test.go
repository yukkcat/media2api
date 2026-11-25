package media

import (
	"strings"
	"testing"

	ic "github.com/yukkcat/media2api/sdk/imagecontract"
)

func TestValidateImageCount(t *testing.T) {
	value := func(n int) *int { return &n }
	for _, test := range []struct {
		name   string
		wanted ic.Count
		actual int
		error  string
	}{
		{"auto empty", ic.Count{Mode: "auto"}, 0, ""},
		{"auto multiple", ic.Count{Mode: "auto"}, 4, ""},
		{"exact matches", ic.Count{Mode: "exact", Value: value(2)}, 2, ""},
		{"exact fewer", ic.Count{Mode: "exact", Value: value(2)}, 1, "requires 2"},
		{"exact excess", ic.Count{Mode: "exact", Value: value(2)}, 3, "requires 2"},
		{"exact empty", ic.Count{Mode: "exact", Value: value(2)}, 0, "requires 2"},
		{"at most matches", ic.Count{Mode: "at_most", Value: value(2)}, 2, ""},
		{"at most fewer", ic.Count{Mode: "at_most", Value: value(2)}, 1, ""},
		{"at most empty", ic.Count{Mode: "at_most", Value: value(2)}, 0, ""},
		{"at most excess", ic.Count{Mode: "at_most", Value: value(2)}, 3, "exceeded"},
		{"negative actual", ic.Count{Mode: "auto"}, -1, "negative"},
		{"auto with value", ic.Count{Mode: "auto", Value: value(1)}, 1, "cannot specify"},
		{"exact missing value", ic.Count{Mode: "exact"}, 1, "positive value"},
		{"at most missing value", ic.Count{Mode: "at_most"}, 1, "positive value"},
		{"exact zero value", ic.Count{Mode: "exact", Value: value(0)}, 0, "positive value"},
		{"at most negative value", ic.Count{Mode: "at_most", Value: value(-1)}, 0, "positive value"},
		{"missing mode", ic.Count{}, 1, "unsupported"},
		{"unknown mode", ic.Count{Mode: "candidate", Value: value(1)}, 1, "unsupported"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateImageCount(test.wanted, test.actual)
			if test.error == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.error) {
				t.Fatalf("error = %v, want %q", err, test.error)
			}
		})
	}
}
