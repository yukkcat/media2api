package main

import (
	"net/http"
	"testing"
	"time"
)

func TestParseConfigDefaultsAndHeaders(t *testing.T) {
	values := map[string]string{
		"MEDIA2API_LOADTEST_URL":         "http://example.test/v1/jobs",
		"MEDIA2API_LOADTEST_REQUESTS":    "42",
		"MEDIA2API_LOADTEST_CONCURRENCY": "7",
		"MEDIA2API_LOADTEST_TIMEOUT":     "2s",
	}
	config, err := parseConfig([]string{"--header", "X-Test: one", "--header", "X-Test: two"}, func(name string) (string, bool) {
		value, ok := values[name]
		return value, ok
	})
	if err != nil {
		t.Fatalf("parseConfig() error = %v", err)
	}
	if config.URL != values["MEDIA2API_LOADTEST_URL"] || config.Requests != 42 || config.Concurrency != 7 || config.Timeout != 2*time.Second {
		t.Fatalf("config = %+v", config)
	}
	if got := config.Headers.Values("X-Test"); len(got) != 2 || got[0] != "one" || got[1] != "two" {
		t.Fatalf("headers = %v", got)
	}
}

func TestParseConfigRejectsUnsafeOrInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		args []string
	}{
		{name: "invalid scheme", args: []string{"--url", "ftp://example.test"}},
		{name: "userinfo", args: []string{"--url", "http://user:pass@example.test"}},
		{name: "zero requests", args: []string{"--requests", "0"}},
		{name: "invalid header", args: []string{"--header", "missing-value"}},
		{name: "invalid header name", args: []string{"--header", "Bad Header: value"}},
		{name: "token newline", args: []string{"--token", "secret\nvalue"}},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			if _, err := parseConfig(testCase.args, nil); err == nil {
				t.Fatal("parseConfig() unexpectedly succeeded")
			}
		})
	}
}

func TestParseConfigRejectsInvalidEnvironmentValues(t *testing.T) {
	for name, value := range map[string]string{
		"MEDIA2API_LOADTEST_REQUESTS":           "12oops",
		"MEDIA2API_LOADTEST_CONCURRENCY":        "many",
		"MEDIA2API_LOADTEST_TIMEOUT":            "soon",
		"MEDIA2API_LOADTEST_MAX_RESPONSE_BYTES": "large",
	} {
		_, err := parseConfig(nil, func(candidate string) (string, bool) {
			return value, candidate == name
		})
		if err == nil {
			t.Fatalf("parseConfig() with %s unexpectedly succeeded", name)
		}
	}
}

func TestParseConfigCanonicalizesAuthHeader(t *testing.T) {
	config, err := parseConfig([]string{"--auth-header", "x-test-key", "--header", "Content-Type: application/custom"}, nil)
	if err != nil {
		t.Fatalf("parseConfig() error = %v", err)
	}
	if config.AuthHeader != http.CanonicalHeaderKey("x-test-key") || config.Headers.Get("Content-Type") != "application/custom" {
		t.Fatalf("config = %+v", config)
	}
}
