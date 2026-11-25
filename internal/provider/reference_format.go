package provider

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
)

// ReferenceFormat selects a transport that the target endpoint can actually
// encode. Multipart uploads count as BASE64 (bytes), not URL transport.
func ReferenceFormat(policy channelpolicy.Media, ref media.ArtifactReference, supportsURL, supportsBytes bool) (string, error) {
	if !supportsURL && !supportsBytes {
		return "", fmt.Errorf("target image endpoint does not accept references")
	}
	if ref.SourceFormat != "" && ref.SourceFormat != "URL" && ref.SourceFormat != "BASE64" {
		return "", fmt.Errorf("invalid reference source format %q", ref.SourceFormat)
	}
	if policy.ReferenceTransport != "" {
		format := policy.ReferenceTransport
		switch format {
		case "AUTO":
			// Artifacts already contain verified bytes. Prefer a direct byte
			// representation when supported, avoiding a public-URL dependency.
			format = "URL"
			if supportsBytes {
				format = "BASE64"
			}
		case "URL", "BASE64":
		default:
			return "", fmt.Errorf("invalid reference transport %q", format)
		}
		if (format == "URL" && !supportsURL) || (format == "BASE64" && !supportsBytes) {
			return "", fmt.Errorf("target image endpoint does not support %s references", format)
		}
		return format, nil
	}
	format := policy.ReferenceFormat
	if format != "" && format != "INHERIT" && format != "URL" && format != "BASE64" {
		return "", fmt.Errorf("invalid reference transport %q", format)
	}
	// An unmarked historical Attempt keeps the original opt-in semantics.
	// Never reinterpret an already accepted execution snapshot as AUTO.
	if policy.ReferenceConversion == nil || !*policy.ReferenceConversion {
		format = ref.SourceFormat
		if format == "" {
			// Internal artifacts and multipart uploads have no external transport.
			if supportsBytes {
				format = "BASE64"
			} else {
				format = "URL"
			}
		}
	} else if format != "URL" && format != "BASE64" {
		return "", fmt.Errorf("enabled reference conversion requires URL or BASE64 target")
	}
	if (format == "URL" && !supportsURL) || (format == "BASE64" && !supportsBytes) {
		return "", fmt.Errorf("target image endpoint does not support %s references", format)
	}
	return format, nil
}
