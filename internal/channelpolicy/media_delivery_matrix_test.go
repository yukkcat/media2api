package channelpolicy

import "testing"

func TestResolveMediaDeliveryAndSavePolicyMatrix(t *testing.T) {
	tests := []struct {
		name                   string
		defaults, channel      Media
		requested, fallback    string
		wantSave, wantDelivery string
		wantForced             bool
	}{
		{name: "defaults to on demand", requested: "URL", fallback: "BASE64", wantSave: SaveOnDemand, wantDelivery: "FORCE_URL"},
		{name: "managed inherited from system", defaults: Media{OutputSaveMode: SaveManaged}, channel: Media{OutputSaveMode: "INHERIT"}, requested: "BASE64", fallback: "URL", wantSave: SaveManaged, wantDelivery: "FORCE_BASE64"},
		{name: "channel overrides managed", defaults: Media{OutputSaveMode: SaveManaged}, channel: Media{OutputSaveMode: SaveOnDemand}, requested: "URL", fallback: "BASE64", wantSave: SaveOnDemand, wantDelivery: "FORCE_URL"},
		{name: "native response ignores local delivery setting", defaults: Media{ResponseFormatMode: "NATIVE", Delivery: "FORCE_BASE64"}, requested: "URL", fallback: "BASE64", wantSave: SaveOnDemand, wantDelivery: "FORCE_URL"},
		{name: "local default yields to client", defaults: Media{ResponseFormatMode: "LOCAL", Delivery: "DEFAULT_URL"}, requested: "BASE64", fallback: "URL", wantSave: SaveOnDemand, wantDelivery: "FORCE_BASE64"},
		{name: "local forced delivery overrides client", defaults: Media{ResponseFormatMode: "LOCAL", Delivery: "FORCE_URL"}, requested: "BASE64", fallback: "BASE64", wantSave: SaveOnDemand, wantDelivery: "FORCE_URL", wantForced: true},
		{name: "channel native disables system force", defaults: Media{ResponseFormatMode: "LOCAL", Delivery: "FORCE_URL"}, channel: Media{ResponseFormatMode: "NATIVE"}, requested: "BASE64", fallback: "URL", wantSave: SaveOnDemand, wantDelivery: "FORCE_BASE64"},
		{name: "channel force overrides system", defaults: Media{ResponseFormatMode: "LOCAL", Delivery: "FORCE_URL"}, channel: Media{ResponseFormatMode: "LOCAL", Delivery: "FORCE_BASE64"}, requested: "URL", fallback: "URL", wantSave: SaveOnDemand, wantDelivery: "FORCE_BASE64", wantForced: true},
		{name: "fallback follows protocol", fallback: "BASE64", wantSave: SaveOnDemand, wantDelivery: "FORCE_BASE64"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveMedia(tc.defaults, tc.channel, tc.requested, tc.fallback, "")
			if err := got.ValidateResolved(); err != nil {
				t.Fatal(err)
			}
			if got.OutputSaveMode != tc.wantSave || got.Delivery != tc.wantDelivery || got.DeliveryForced != tc.wantForced {
				t.Fatalf("got save=%q delivery=%q forced=%t; want %q %q %t", got.OutputSaveMode, got.Delivery, got.DeliveryForced, tc.wantSave, tc.wantDelivery, tc.wantForced)
			}
		})
	}
}

func TestResolveMediaLocalOutputFormatPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                string
		defaults, channel   Media
		requested, wantMIME string
	}{
		{name: "native output ignores local conversion", defaults: Media{OutputFormatMode: "NATIVE", OutputFormat: "JPEG"}, requested: "image/png"},
		{name: "system local format", defaults: Media{OutputFormatMode: "LOCAL", OutputFormat: "JPEG"}, wantMIME: "image/jpeg"},
		{name: "client format overrides system default", defaults: Media{OutputFormatMode: "LOCAL", OutputFormat: "JPEG"}, requested: "image/png", wantMIME: "image/png"},
		{name: "channel format overrides request", defaults: Media{OutputFormatMode: "LOCAL", OutputFormat: "JPEG"}, channel: Media{OutputFormat: "WEBP"}, requested: "image/png", wantMIME: "image/webp"},
		{name: "channel request uses client format", defaults: Media{OutputFormatMode: "LOCAL", OutputFormat: "JPEG"}, channel: Media{OutputFormat: "REQUEST"}, requested: "image/png", wantMIME: "image/png"},
		{name: "channel native disables local conversion", defaults: Media{OutputFormatMode: "LOCAL", OutputFormat: "JPEG"}, channel: Media{OutputFormatMode: "NATIVE"}, requested: "image/png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveMedia(tc.defaults, tc.channel, "URL", "URL", tc.requested)
			if err := got.ValidateResolved(); err != nil {
				t.Fatal(err)
			}
			if got.OutputMIME() != tc.wantMIME {
				t.Fatalf("resolved output MIME = %q, want %q", got.OutputMIME(), tc.wantMIME)
			}
		})
	}
}
