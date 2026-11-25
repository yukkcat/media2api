package media

import "testing"

func TestValidDirectImageURLChecksOnlyDeliveryShape(t *testing.T) {
	for _, u := range []string{
		"https://cdn.example.com/image.png?sig=a%2Fb&expires=100",
		"https://cdn.example.com/image.png#fragment",
		"https://public-cdn.r2.dev/image.png?X-Goog-Api-Key=opaque&access_token=opaque",
		"http://127.0.0.1:8080/image.png",
		"https://media.internal/image.png",
		"https://cdn.example.com:8443/image.png",
		"https://[2001:db8::1]/image.png",
	} {
		if !ValidDirectImageURL(u) {
			t.Errorf("provider URL rejected: %s", u)
		}
	}
}

func TestValidDirectImageURLRejectsMalformedLinks(t *testing.T) {
	for _, u := range []string{
		"",
		" image.png",
		"https://",
		"ftp://cdn.example.com/image.png",
		"https://user:pass@cdn.example.com/image.png",
		"https://cdn.example.com/image.png\nnext",
	} {
		if ValidDirectImageURL(u) {
			t.Errorf("malformed provider URL accepted: %q", u)
		}
	}
}
