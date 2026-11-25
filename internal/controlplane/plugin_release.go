package controlplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/egress"
)

const PluginReleaseSchema = "media2api.protocol-plugin/1"
const MaxPluginReleaseBytes = 320 << 10
const MaxPluginSourceIndexBytes = 160 << 10

var ErrPluginReleaseUnavailable = errors.New("GitHub plugin release could not be read")

type PluginReleaseRequest struct {
	URL            string `json:"url"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}
type PluginReleasePreview struct {
	SourceURL string              `json:"source_url"`
	SHA256    string              `json:"sha256"`
	Plugin    ProtocolPluginInput `json:"plugin"`
}
type PluginReleaseReader interface {
	Preview(context.Context, PluginReleaseRequest) (PluginReleasePreview, error)
}
type pluginReleaseFetcher interface {
	Open(context.Context, string) (artifactfetch.Result, error)
}
type GitHubPluginReleases struct{ fetcher pluginReleaseFetcher }

func NewGitHubPluginReleases(factory *egress.Factory) (*GitHubPluginReleases, error) {
	fetcher, err := artifactfetch.New(artifactfetch.FetchPolicy{Accept: "application/json, text/plain", DisallowRedirects: true, MaxBytes: MaxPluginReleaseBytes, RequestTimeout: 20 * time.Second, Egress: factory, AllowedMIMEs: map[string]struct{}{"application/json": {}, "text/plain": {}, "application/octet-stream": {}}})
	if err != nil {
		return nil, err
	}
	return &GitHubPluginReleases{fetcher: fetcher}, nil
}

// Preview reads declarations only. The existing explicit save/publish commands
// remain the sole mutation path; this cannot install code or rebind channels.
func (r *GitHubPluginReleases) Preview(ctx context.Context, request PluginReleaseRequest) (PluginReleasePreview, error) {
	source, err := githubPluginURL(request.URL)
	if err != nil {
		return PluginReleasePreview{}, err
	}
	if request.ExpectedSHA256 != "" && !releaseDigest.MatchString(request.ExpectedSHA256) {
		return PluginReleasePreview{}, fmt.Errorf("%w: SHA256 must contain 64 lowercase hexadecimal characters", ErrInvalidArgument)
	}
	if r == nil || r.fetcher == nil {
		return PluginReleasePreview{}, ErrPluginReleaseUnavailable
	}
	response, err := r.fetcher.Open(ctx, source)
	if err != nil {
		return PluginReleasePreview{}, fmt.Errorf("%w: %w", ErrPluginReleaseUnavailable, err)
	}
	defer func() { _ = response.Body.Close() }()
	// Raw GitHub files should not redirect to a different source.
	if response.FinalURL != source {
		return PluginReleasePreview{}, ErrPluginReleaseUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxPluginReleaseBytes+1))
	if err != nil {
		return PluginReleasePreview{}, fmt.Errorf("%w: %w", ErrPluginReleaseUnavailable, err)
	}
	if len(raw) > MaxPluginReleaseBytes {
		return PluginReleasePreview{}, fmt.Errorf("%w: plugin package exceeds %d KiB", ErrInvalidArgument, MaxPluginReleaseBytes/1024)
	}
	digest := sha256.Sum256(raw)
	sum := hex.EncodeToString(digest[:])
	if request.ExpectedSHA256 != "" && request.ExpectedSHA256 != sum {
		return PluginReleasePreview{}, fmt.Errorf("%w: plugin package SHA256 does not match", ErrInvalidArgument)
	}
	input, err := parsePluginRelease(raw)
	if err != nil {
		return PluginReleasePreview{}, err
	}
	return PluginReleasePreview{SourceURL: source, SHA256: sum, Plugin: input}, nil
}

var releaseDigest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var githubSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func githubPluginURL(raw string) (string, error) {
	invalid := func() (string, error) {
		return "", fmt.Errorf("%w: use a public GitHub JSON file URL", ErrInvalidArgument)
	}
	if len(raw) > 2048 || strings.TrimSpace(raw) != raw || strings.ContainsAny(raw, "?#%\r\n\t") {
		return invalid()
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return invalid()
	}
	parts := strings.Split(strings.TrimPrefix(u.Path, "/"), "/")
	if u.Host == "github.com" {
		if len(parts) < 5 || parts[2] != "blob" {
			return invalid()
		}
		parts = append(parts[:2], parts[3:]...)
	} else if u.Host != "raw.githubusercontent.com" {
		return invalid()
	}
	if len(parts) < 4 {
		return invalid()
	}
	for _, part := range parts {
		if !githubSegment.MatchString(part) || part == "." || part == ".." {
			return invalid()
		}
	}
	if !strings.HasSuffix(parts[len(parts)-1], ".json") {
		return invalid()
	}
	return "https://raw.githubusercontent.com/" + strings.Join(parts, "/"), nil
}

func parsePluginRelease(raw []byte) (ProtocolPluginInput, error) {
	return ParseProtocolPluginRelease(raw)
}

// ParseProtocolPluginRelease validates a local or remote package using the same
// bounded schema. Executor availability is checked against the host at install.
func ParseProtocolPluginRelease(raw []byte) (ProtocolPluginInput, error) {
	invalid := func() (ProtocolPluginInput, error) {
		return ProtocolPluginInput{}, fmt.Errorf("%w: invalid plugin package; expected schema %s and both protocol definitions", ErrInvalidArgument, PluginReleaseSchema)
	}
	if len(raw) == 0 || len(raw) > MaxPluginReleaseBytes || !utf8.Valid(raw) {
		return invalid()
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := uniqueReleaseJSON(decoder, 0); err != nil {
		return invalid()
	}
	if _, err := decoder.Token(); err != io.EOF {
		return invalid()
	}
	var release struct {
		SchemaVersion string `json:"schema_version"`
		ProtocolPluginInput
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&release); err != nil || release.SchemaVersion != PluginReleaseSchema {
		return invalid()
	}
	if len(release.ClientDefinition) > 65536 || len(release.ProviderDefinition) > 65536 {
		return invalid()
	}
	if release.Documentation != nil {
		if err := release.Documentation.Validate(); err != nil {
			return ProtocolPluginInput{}, fmt.Errorf("%w: invalid plugin documentation: %w", ErrInvalidArgument, err)
		}
	}
	validated, err := ValidateProtocolPlugin(release.ProtocolPluginInput)
	if err != nil {
		return invalid()
	}
	return validated.Input, nil
}

// Reject duplicate keys before decoding RawMessages, including nested template
// definitions. Two parsers must never interpret a release differently.
func uniqueReleaseJSON(decoder *json.Decoder, depth int) error {
	if depth > 128 {
		return errors.New("JSON nesting limit exceeded")
	}
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delimiter {
	case '{':
		keys := map[string]bool{}
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok || keys[key] {
				return errors.New("duplicate JSON key")
			}
			keys[key] = true
			if err = uniqueReleaseJSON(decoder, depth+1); err != nil {
				return err
			}
		}
	case '[':
		for decoder.More() {
			if err := uniqueReleaseJSON(decoder, depth+1); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON delimiter")
	}
	_, err = decoder.Token()
	return err
}
