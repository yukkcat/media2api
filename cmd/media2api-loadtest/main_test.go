package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("run(--help) exit code = %d, stderr = %q", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("run(--help) wrote stdout = %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "Usage: media2api-loadtest") || strings.Contains(stderr.String(), "idempotency-mode") {
		t.Fatalf("help output = %q", stderr.String())
	}
}
