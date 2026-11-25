package webhook

import (
	"context"
	"errors"
	"testing"
)

func TestEnvSecretResolverUsesConstrainedReference(t *testing.T) {
	values := map[string]string{
		"MEDIA2API_WEBHOOK_SECRET_CALLBACK": "secret-value",
	}
	resolver, err := NewEnvSecretResolver("MEDIA2API_WEBHOOK_SECRET_")
	if err != nil {
		t.Fatalf("NewEnvSecretResolver() error = %v", err)
	}
	resolver.Lookup = func(key string) (string, bool) {
		value, ok := values[key]
		return value, ok
	}
	resolved, err := resolver.Resolve(context.Background(), "CALLBACK")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if string(resolved) != "secret-value" {
		t.Fatalf("Resolve() = %q", resolved)
	}
	if _, err := resolver.Resolve(context.Background(), "CALLBACK/../OTHER"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("Resolve() error = %v, want ErrSecretUnavailable", err)
	}
}

func TestEnvSecretResolverFailsClosedWhenMissing(t *testing.T) {
	resolver, err := NewEnvSecretResolver("TEST_PREFIX_")
	if err != nil {
		t.Fatalf("NewEnvSecretResolver() error = %v", err)
	}
	resolver.Lookup = func(string) (string, bool) { return "", false }
	if _, err := resolver.Resolve(context.Background(), "CALLBACK"); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("Resolve() error = %v, want ErrSecretUnavailable", err)
	}
}

func TestMemorySecretResolverCopiesValues(t *testing.T) {
	original := []byte("secret")
	resolver := NewMemorySecretResolver(map[string][]byte{"callback": original})
	original[0] = 'X'
	value, err := resolver.Resolve(context.Background(), "callback")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if string(value) != "secret" {
		t.Fatalf("Resolve() = %q, want copied original", value)
	}
	value[0] = 'Y'
	valueAgain, err := resolver.Resolve(context.Background(), "callback")
	if err != nil {
		t.Fatalf("second Resolve() error = %v", err)
	}
	if string(valueAgain) != "secret" {
		t.Fatalf("second Resolve() = %q, resolver value was mutated", valueAgain)
	}
}
