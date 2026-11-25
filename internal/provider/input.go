package provider

import (
	"context"
	"fmt"
	"io"
	"net/url"

	"github.com/yukkcat/media2api/internal/media"
)

// Input is one tenant-authorized Artifact stream supplied to a provider
// adapter. The resolver owns the authorization and storage lookup; the
// adapter consumes and closes Reader exactly once.
type Input struct {
	Reader    io.ReadCloser
	MediaType string
	Filename  string
	SizeBytes int64
}

// InputResolver opens a fresh bounded stream for one canonical Artifact
// reference. Implementations must authorize the reference against the
// immutable execution Job before opening the object.
type InputResolver interface {
	Open(context.Context, ExecutionSnapshot, media.ArtifactReference) (Input, error)
}

// InputURLResolver signs a stored input only after authorizing its Job binding.
// URLs are transient provider transport values, never durable IR content.
type InputURLResolver interface {
	URL(context.Context, ExecutionSnapshot, media.ArtifactReference) (string, error)
}

// ResolveInputURL obtains a URL only through the authorized Artifact resolver.
func ResolveInputURL(ctx context.Context, resolver InputResolver, snapshot ExecutionSnapshot, ref media.ArtifactReference) (string, error) {
	urls, ok := resolver.(InputURLResolver)
	if !ok {
		return "", fmt.Errorf("authorized input URL resolver is unavailable")
	}
	value, err := urls.URL(ctx, snapshot, ref)
	if err != nil {
		return "", err
	}
	if err := ValidateInputURL(value); err != nil {
		return "", err
	}
	return value, nil
}

func ValidateInputURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return fmt.Errorf("input URL must be an absolute HTTP(S) URL without userinfo or fragment")
	}
	return nil
}

// SigningCredentials are decrypted only while constructing an executor.
type SigningCredentials struct {
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token,omitempty"`
}
