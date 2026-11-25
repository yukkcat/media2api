package postgres

import (
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func TestJimengTypedCredentialMaterial(t *testing.T) {
	material, err := parseCredentialMaterial([]byte(`{"access_key_id":"test-ak","secret_access_key":"test-sk","session_token":"test-session"}`))
	if err != nil || material.Signing == nil || material.APIKey != "" || len(material.Headers) != 0 {
		t.Fatal("signing credential interpreted as an API key or headers")
	}
	if material.Signing.AccessKeyID != "test-ak" || material.Signing.SecretAccessKey != "test-sk" || material.Signing.SessionToken != "test-session" {
		t.Fatal("lost typed signing fields")
	}
	revision, ok := builtin.DefaultCatalog().Resolve(provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: jsonimage.Jimeng.AdapterRevision()})
	if !ok {
		t.Fatal("Jimeng supplier plugin missing")
	}
	if _, err := revision.NewExecutor(builtin.ExecutorConfig{Signing: material.Signing}); err != nil {
		t.Fatal(err)
	}
	if _, err := revision.NewExecutor(builtin.ExecutorConfig{APIKey: "wrong-format"}); err == nil {
		t.Fatal("missing AK/SK accepted")
	}
	for _, raw := range []string{`{"access_key_id":"ak"}`, `{"secret_access_key":"sk"}`, `{"session_token":"token"}`, `{"access_key_id":"ak\n","secret_access_key":"sk"}`, `{"access_key_id":4,"secret_access_key":"sk"}`} {
		if _, err := parseCredentialMaterial([]byte(raw)); err == nil {
			t.Fatal("malformed signing credential accepted")
		}
	}
	ordinary, err := parseCredentialMaterial([]byte("ordinary-api-key"))
	if err != nil || ordinary.APIKey != "ordinary-api-key" || ordinary.Signing != nil {
		t.Fatal("ordinary API credential regressed")
	}
}
