package media

import (
	"net/url"
	"strings"
)

// ValidDirectImageURL checks only the URL shape needed to deliver a provider
// link as text. It never resolves, fetches, or classifies the destination;
// Base64 conversion uses artifactfetch and its egress policy separately.
func ValidDirectImageURL(raw string) bool {
	if len(raw) == 0 || len(raw) > 8192 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "\\\r\n\t") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && u.Hostname() != ""
}
