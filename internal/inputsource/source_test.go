package inputsource

import (
	"strings"
	"testing"
)

func TestNormalizeURLImagePreservesSignedURLAndCanonicalizesMIME(t *testing.T) {
	const rawURL = "https://cdn.example/image?token=a%2Fb%2BC&expires=123"
	for _, declared := range []string{"image/jpg", "IMAGE/JPEG", "image/jpeg; charset=binary", " image/jpeg "} {
		source, err := NormalizeURLImage(rawURL, declared)
		if err != nil || source.URL != rawURL || source.MediaType != "image/jpeg" {
			t.Fatalf("NormalizeURLImage(%q) = %+v, %v", declared, source, err)
		}
	}
}

func TestNormalizeURLImageRejectsInvalidSources(t *testing.T) {
	for _, rawURL := range []string{"", "http://cdn.example/image", "https://user:password@cdn.example/image", "https://cdn.example/image#fragment", "https://cdn.example/image#", " https://cdn.example/image", "https://cdn.example/\timage", "https://:443/image", "https://cdn.example:/image", "https://cdn.example:0/image", "https://cdn.example:65536/image", "https://cdn.example:abc/image", "https://cdn.example/" + strings.Repeat("x", MaxURLBytes)} {
		if _, err := NormalizeURLImage(rawURL, "image/png"); err == nil {
			t.Errorf("accepted invalid URL %q", rawURL)
		}
	}
	for _, mediaType := range []string{"image/avif", "image/svg+xml", "text/plain", "image/"} {
		if _, err := NormalizeURLImage("https://cdn.example/image", mediaType); err == nil {
			t.Errorf("accepted unsupported MIME %q", mediaType)
		}
	}
}

func TestParseHTTPSURLHonorsCallerLimitAndPreservesEncoding(t *testing.T) {
	const raw = "https://cdn.example:443/a%2Fb?token=a%2Fb%2BC"
	parsed, err := ParseHTTPSURL(raw, len(raw))
	if err != nil || parsed.String() != raw {
		t.Fatalf("ParseHTTPSURL() = %v, %v", parsed, err)
	}
	if _, err := ParseHTTPSURL(raw, len(raw)-1); err == nil {
		t.Fatal("URL larger than caller limit was accepted")
	}
}

func TestSupportedImageMediaTypesReturnsIndependentCanonicalSet(t *testing.T) {
	types := SupportedImageMediaTypes()
	if len(types) != 4 {
		t.Fatalf("supported image type count = %d", len(types))
	}
	for _, value := range types {
		canonical, err := CanonicalImageMediaType(value)
		if err != nil || canonical != value {
			t.Fatalf("supported media type %q is not canonical: %q, %v", value, canonical, err)
		}
	}
	types[0] = "image/invalid"
	if SupportedImageMediaTypes()[0] == types[0] {
		t.Fatal("caller mutated the supported type set")
	}
}
