package provider

import (
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
)

func TestReferenceFormatHonorsEndpointCapabilitiesAndConversionSwitch(t *testing.T) {
	off, on := false, true
	for _, tc := range []struct {
		name, source, target string
		url, bytes           bool
		conversion           *bool
		want                 string
		wantErr              bool
	}{
		{"URL to byte-only endpoint", "URL", "BASE64", false, true, &on, "BASE64", false},
		{"disabled URL conversion", "URL", "BASE64", false, true, &off, "", true},
		{"Base64 to URL-only endpoint", "BASE64", "URL", true, false, &on, "URL", false},
		{"disabled Base64 conversion", "BASE64", "URL", true, false, &off, "", true},
		{"default retains URL", "URL", "", true, true, nil, "URL", false},
		{"default retains bytes", "BASE64", "", true, true, nil, "BASE64", false},
		{"default never guesses byte-only support", "URL", "", false, true, nil, "", true},
		{"default never guesses URL-only support", "BASE64", "", true, false, nil, "", true},
		{"compatible URL retained", "URL", "INHERIT", true, true, &off, "URL", false},
		{"compatible bytes retained", "BASE64", "", false, true, &off, "BASE64", false},
		{"disabled conversion ignores saved URL target", "BASE64", "URL", true, true, &off, "BASE64", false},
		{"disabled conversion ignores saved bytes target", "URL", "BASE64", true, true, &off, "URL", false},
		{"disabled conversion retains bytes on byte-only endpoint", "BASE64", "URL", false, true, &off, "BASE64", false},
		{"disabled conversion retains URL on URL-only endpoint", "URL", "BASE64", true, false, &off, "URL", false},
		{"forced unsupported URL", "BASE64", "URL", false, true, &on, "", true},
		{"forced unsupported bytes", "URL", "BASE64", true, false, &on, "", true},
		{"enabled conversion requires target", "URL", "", true, true, &on, "", true},
		{"auto removed", "URL", "AUTO", true, true, &on, "", true},
		{"invalid source", "AUTO", "", true, true, nil, "", true},
		{"internal artifact chooses bytes", "", "", true, true, nil, "BASE64", false},
		{"internal artifact chooses URL", "", "", true, false, nil, "URL", false},
		{"no reference support", "URL", "", false, false, nil, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := channelpolicy.Media{ReferenceFormat: tc.target, ReferenceConversion: tc.conversion}
			got, err := ReferenceFormat(policy, media.ArtifactReference{SourceFormat: tc.source}, tc.url, tc.bytes)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("format = %q, error = %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestReferenceTransportUsesTargetProtocolInsteadOfCallerEncoding(t *testing.T) {
	on, off := true, false
	for _, tc := range []struct {
		name, mode, source string
		url, bytes         bool
		want               string
		wantErr            bool
	}{
		{"auto URL to bytes", "AUTO", "URL", false, true, "BASE64", false},
		{"auto bytes to URL", "AUTO", "BASE64", true, false, "URL", false},
		{"auto URL source prefers bytes", "AUTO", "URL", true, true, "BASE64", false},
		{"auto bytes source prefers bytes", "AUTO", "BASE64", true, true, "BASE64", false},
		{"auto internal artifact", "AUTO", "", false, true, "BASE64", false},
		{"explicit URL", "URL", "BASE64", true, true, "URL", false},
		{"explicit bytes", "BASE64", "URL", true, true, "BASE64", false},
		{"unsupported URL override", "URL", "BASE64", false, true, "", true},
		{"unsupported bytes override", "BASE64", "URL", true, false, "", true},
		{"unsupported input", "AUTO", "URL", false, false, "", true},
		{"invalid mode", "INHERIT", "URL", true, true, "", true},
		{"invalid source still rejected", "AUTO", "unknown", true, true, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Stale legacy fields cannot override the new frozen transport choice.
			for _, legacy := range []*bool{nil, &on, &off} {
				policy := channelpolicy.Media{ReferenceTransport: tc.mode, ReferenceConversion: legacy, ReferenceFormat: "URL"}
				got, err := ReferenceFormat(policy, media.ArtifactReference{SourceFormat: tc.source}, tc.url, tc.bytes)
				if got != tc.want || (err != nil) != tc.wantErr {
					t.Fatalf("format=%q error=%v; want %q error=%v", got, err, tc.want, tc.wantErr)
				}
			}
		})
	}
}
