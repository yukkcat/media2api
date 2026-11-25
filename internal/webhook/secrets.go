package webhook

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
)

const DefaultSecretEnvPrefix = "MEDIA2API_WEBHOOK_SECRET_"

// EnvSecretResolver is the production resolver. Only a constrained reference
// syntax is accepted so a database value cannot manufacture an arbitrary
// environment-variable lookup. Lookup is injectable for tests and for hosts
// that provide secrets through a process-local environment facade.
type EnvSecretResolver struct {
	Prefix string
	Lookup func(string) (string, bool)
}

func NewEnvSecretResolver(prefix string) (*EnvSecretResolver, error) {
	if prefix == "" {
		prefix = DefaultSecretEnvPrefix
	}
	if strings.ContainsAny(prefix, "=\x00\r\n") {
		return nil, fmt.Errorf("webhook secret environment prefix is invalid")
	}
	return &EnvSecretResolver{Prefix: prefix, Lookup: os.LookupEnv}, nil
}

func (resolver *EnvSecretResolver) Resolve(_ context.Context, reference string) ([]byte, error) {
	if resolver == nil {
		return nil, fmt.Errorf("%w: resolver is not configured", ErrSecretUnavailable)
	}
	if !SecretRefValid(reference) {
		return nil, fmt.Errorf("%w: secret reference is invalid", ErrSecretUnavailable)
	}
	lookup := resolver.Lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	value, ok := lookup(resolver.Prefix + reference)
	if !ok || value == "" {
		// Environment variable names are case-sensitive on Unix and generally
		// case-insensitive on Windows. A normalized fallback makes deployment
		// manifests portable without allowing arbitrary names.
		normalized := resolver.Prefix + strings.ToUpper(strings.ReplaceAll(reference, "-", "_"))
		if normalized != resolver.Prefix+reference {
			value, ok = lookup(normalized)
		}
	}
	if !ok || value == "" {
		return nil, fmt.Errorf("%w: no value for %q", ErrSecretUnavailable, reference)
	}
	return []byte(value), nil
}

// MemorySecretResolver is useful for tests and embedded deployments. Values
// are copied on both write and read so callers cannot mutate resolver state.
type MemorySecretResolver struct {
	mu     sync.RWMutex
	values map[string][]byte
}

func NewMemorySecretResolver(values map[string][]byte) *MemorySecretResolver {
	resolver := &MemorySecretResolver{values: make(map[string][]byte, len(values))}
	for key, value := range values {
		resolver.values[key] = append([]byte(nil), value...)
	}
	return resolver
}

func (resolver *MemorySecretResolver) Set(reference string, value []byte) error {
	if !SecretRefValid(reference) {
		return fmt.Errorf("webhook secret reference is invalid")
	}
	if len(value) == 0 {
		return fmt.Errorf("webhook secret value cannot be empty")
	}
	resolver.mu.Lock()
	defer resolver.mu.Unlock()
	if resolver.values == nil {
		resolver.values = make(map[string][]byte)
	}
	resolver.values[reference] = append([]byte(nil), value...)
	return nil
}

func (resolver *MemorySecretResolver) Resolve(_ context.Context, reference string) ([]byte, error) {
	if resolver == nil {
		return nil, fmt.Errorf("%w: resolver is not configured", ErrSecretUnavailable)
	}
	if !SecretRefValid(reference) {
		return nil, fmt.Errorf("%w: secret reference is invalid", ErrSecretUnavailable)
	}
	resolver.mu.RLock()
	value, ok := resolver.values[reference]
	resolver.mu.RUnlock()
	if !ok || len(value) == 0 {
		return nil, fmt.Errorf("%w: no value for %q", ErrSecretUnavailable, reference)
	}
	return append([]byte(nil), value...), nil
}

var _ SecretResolver = (*EnvSecretResolver)(nil)
var _ SecretResolver = (*MemorySecretResolver)(nil)
