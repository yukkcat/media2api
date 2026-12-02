package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionCommandDoesNotLoadServingConfiguration(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	lookup := func(string) (string, bool) { return "invalid", true }
	code := runCommand([]string{"version"}, lookup, &stdout, &stderr)
	if code != 0 || strings.TrimSpace(stdout.String()) != version || stderr.Len() != 0 {
		t.Fatalf("version returned %d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestSchemaCheckConfigurationFailureIsNotIncompatibility(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	lookup := func(string) (string, bool) { return "", false }
	code := runCommand([]string{"check-schema", "--not-a-valid-flag"}, lookup, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("configuration failure returned %d, want 1", code)
	}
}
