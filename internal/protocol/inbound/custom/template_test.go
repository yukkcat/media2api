package custom

import (
	"strings"
	"testing"
)

func TestCompileRejectsRevisionThatDoesNotStartWithAlphanumeric(t *testing.T) {
	t.Parallel()
	base := baseDefinition(ModeAsync, ProjectionMetadata)
	for _, revision := range []string{".images-v1", "~images-v1", "-images-v1"} {
		base.Revision = revision
		if _, err := Compile(base); err == nil || !strings.Contains(err.Error(), "revision") {
			t.Errorf("Compile(%q) error = %v, want revision validation error", revision, err)
		}
	}
}
