package postgres

import (
	"testing"
)

func TestNormalizeBootstrapConfigTrimsNames(t *testing.T) {
	t.Parallel()
	config := DefaultBootstrapConfig()
	spaced := config
	spaced.ProfileName = "  " + config.ProfileName + "  "
	spaced.TenantName = "  " + config.TenantName + "  "
	normalized, err := normalizeBootstrapConfig(spaced)
	if err != nil {
		t.Fatal(err)
	}
	if normalized != config {
		t.Fatalf("normalized = %+v, want %+v", normalized, config)
	}
}

func TestNormalizeBootstrapConfigRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	tests := map[string]func(*BootstrapConfig){
		"profile": func(config *BootstrapConfig) { config.ProfileName = "Not Valid" },
		"tenant":  func(config *BootstrapConfig) { config.TenantName = "" },
	}
	for name, mutate := range tests {
		name, mutate := name, mutate
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			config := DefaultBootstrapConfig()
			mutate(&config)
			if _, err := normalizeBootstrapConfig(config); err == nil {
				t.Fatalf("normalizeBootstrapConfig(%+v) expected an error", config)
			}
		})
	}
}
