package main

import (
	"bytes"
	"strings"
	"testing"

	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
)

func TestParseBootstrapConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	defaults, err := parseBootstrapConfig(nil)
	if err != nil {
		t.Fatalf("parseBootstrapConfig(defaults) error = %v", err)
	}
	if defaults != postgresplatform.DefaultBootstrapConfig() {
		t.Fatalf("defaults = %+v", defaults)
	}

	config, err := parseBootstrapConfig([]string{
		"--profile=staging",
		"--tenant-name=Staging Tenant",
	})
	if err != nil {
		t.Fatalf("parseBootstrapConfig(overrides) error = %v", err)
	}
	if config.ProfileName != "staging" || config.TenantName != "Staging Tenant" {
		t.Fatalf("overrides = %+v", config)
	}
}

func TestRunCommandBootstrapValidatesRuntimeConfigurationBeforeConnecting(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		values map[string]string
		want   string
	}{
		{name: "database", values: map[string]string{}, want: "DATABASE_URL is required"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var stdout bytes.Buffer
			var stderr bytes.Buffer
			lookup := func(key string) (string, bool) {
				value, ok := test.values[key]
				return value, ok
			}
			if code := runCommand([]string{"bootstrap"}, lookup, &stdout, &stderr); code != 1 {
				t.Fatalf("runCommand() code = %d, want 1", code)
			}
			if stdout.Len() != 0 || !strings.Contains(stderr.String(), test.want) {
				t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
			}
		})
	}
}

func TestRunCommandMaintenanceRoleOverrideWinsOverEnvironment(t *testing.T) {
	t.Parallel()

	lookup := func(key string) (string, bool) {
		if key == "MEDIA2API_ROLE" {
			return "operator", true
		}
		return "", false
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := runCommand([]string{"bootstrap"}, lookup, &stdout, &stderr); code != 1 {
		t.Fatalf("runCommand() code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "DATABASE_URL is required") {
		t.Fatalf("stderr = %q, want database validation instead of operator token validation", stderr.String())
	}
}

func TestParseBootstrapConfigRejectsUnknownAndPositionalArguments(t *testing.T) {
	t.Parallel()

	for _, args := range [][]string{{"--unknown=true"}, {"extra"}, {"--credit-balance=nope"}, {"--model-id=image-pro"}, {"--customer-per-output=1"}, {"--provider-per-output=1"}} {
		if _, err := parseBootstrapConfig(args); err == nil {
			t.Fatalf("parseBootstrapConfig(%v) expected an error", args)
		}
	}
}
