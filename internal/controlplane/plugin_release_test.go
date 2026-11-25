package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/artifactfetch"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

type releaseFetcherFunc func(context.Context, string) (artifactfetch.Result, error)

func (f releaseFetcherFunc) Open(ctx context.Context, url string) (artifactfetch.Result, error) {
	return f(ctx, url)
}
func releaseJSON(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(struct {
		SchemaVersion string `json:"schema_version"`
		ProtocolPluginInput
	}{PluginReleaseSchema, protocolPluginInput()})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestGitHubPluginURL(t *testing.T) {
	want := "https://raw.githubusercontent.com/owner/repo/v1.0.0/plugins/images.json"
	for _, raw := range []string{want, "https://github.com/owner/repo/blob/v1.0.0/plugins/images.json"} {
		got, err := githubPluginURL(raw)
		if err != nil || got != want {
			t.Errorf("%s: %s %v", raw, got, err)
		}
	}
	for _, raw := range []string{"http://github.com/o/r/blob/main/p.json", "https://github.com.evil.test/o/r/blob/main/p.json", "https://raw.githubusercontent.com:443/o/r/main/p.json", "https://u:p@github.com/o/r/blob/main/p.json", "https://github.com/o/r/blob/main/../p.json", "https://github.com/o/r/blob/main/%70.json", want + "?", want + "#", want + "?token=secret", "https://127.0.0.1/p.json", "https://github.com/o/r/raw/main/p.json", "https://raw.githubusercontent.com/o/r/main/p.go", "https://raw.githubusercontent.com/o//main/p.json"} {
		if _, err := githubPluginURL(raw); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("accepted %s: %v", raw, err)
		}
	}
}

func TestParsePluginRelease(t *testing.T) {
	if PluginReleaseSchema != "media2api.protocol-plugin/1" {
		t.Fatalf("plugin package schema changed unexpectedly: %s", PluginReleaseSchema)
	}
	raw := releaseJSON(t)
	got, err := parsePluginRelease(raw)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := ValidateProtocolPlugin(protocolPluginInput())
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != normalized.Input.ID || got.Version != "1.0.0" || string(got.ClientDefinition) != string(normalized.Input.ClientDefinition) || string(got.ProviderDefinition) != string(normalized.Input.ProviderDefinition) {
		t.Fatal("release lost exact identity or normalized definitions")
	}
	packageWithDocs := protocolPluginInput()
	packageWithDocs.Documentation = &publicplugin.Documentation{SchemaVersion: "v1", Summary: "Guide", Audience: "Callers", Overview: []publicplugin.DocField{}, Models: []publicplugin.DocModel{}, Operations: []publicplugin.DocOperation{}, Examples: []publicplugin.DocExample{}}
	rawWithDocs, err := json.Marshal(struct {
		SchemaVersion string `json:"schema_version"`
		ProtocolPluginInput
	}{PluginReleaseSchema, packageWithDocs})
	if err != nil {
		t.Fatal(err)
	}
	withDocs, err := parsePluginRelease(rawWithDocs)
	if err != nil || withDocs.Documentation == nil || withDocs.Documentation.Summary != "Guide" {
		t.Fatalf("release documentation was lost: %+v %v", withDocs.Documentation, err)
	}
	for name, bad := range map[string][]byte{
		"schema":                []byte(strings.Replace(string(raw), PluginReleaseSchema, "wrong", 1)),
		"unsupported_schema_v2": []byte(strings.Replace(string(raw), PluginReleaseSchema, "media2api.protocol-plugin/2", 1)),
		"unknown":               []byte(strings.Replace(string(raw), "{", `{"executable":"run.sh",`, 1)),
		"duplicate":             []byte(strings.Replace(string(raw), "{", `{"id":"other",`, 1)),
		"nested_duplicate":      []byte(strings.Replace(string(raw), `"client_definition":{`, `"client_definition":{"revision":"duplicate",`, 1)),
		"invalid_template":      []byte(strings.Replace(string(raw), `"provider_definition":{`, `"provider_definition":{"unexpected":true,`, 1)),
		"trailing":              append(append([]byte(nil), raw...), []byte(` {}`)...),
		"missing":               []byte(`{"schema_version":"media2api.protocol-plugin/1","id":"test"}`),
		"array":                 []byte(`[]`), "null": []byte(`null`), "utf8": {255},
		"oversize": []byte(strings.Repeat(" ", MaxPluginReleaseBytes+1)),
		"deep":     []byte(strings.Repeat("[", 130) + "0" + strings.Repeat("]", 130)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parsePluginRelease(bad); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("invalid package accepted: %v", err)
			}
		})
	}
}

func TestGitHubPluginPreview(t *testing.T) {
	raw := releaseJSON(t)
	digest := sha256.Sum256(raw)
	sum := hex.EncodeToString(digest[:])
	calls := 0
	reader := &GitHubPluginReleases{fetcher: releaseFetcherFunc(func(_ context.Context, url string) (artifactfetch.Result, error) {
		calls++
		if url != "https://raw.githubusercontent.com/owner/repo/main/plugin.json" {
			t.Errorf("source=%s", url)
		}
		return artifactfetch.Result{Body: io.NopCloser(strings.NewReader(string(raw))), FinalURL: url}, nil
	})}
	request := PluginReleaseRequest{URL: "https://github.com/owner/repo/blob/main/plugin.json", ExpectedSHA256: sum}
	got, err := reader.Preview(context.Background(), request)
	if err != nil || got.SHA256 != sum || got.Plugin.Version != "1.0.0" {
		t.Fatalf("preview=%+v %v", got, err)
	}
	request.ExpectedSHA256 = strings.Repeat("0", 64)
	if _, err = reader.Preview(context.Background(), request); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("mismatch accepted: %v", err)
	}
	request.ExpectedSHA256 = "bad"
	if _, err = reader.Preview(context.Background(), request); !errors.Is(err, ErrInvalidArgument) || calls != 2 {
		t.Fatalf("invalid hash reached network: calls=%d err=%v", calls, err)
	}
	request.ExpectedSHA256 = ""
	reader.fetcher = releaseFetcherFunc(func(context.Context, string) (artifactfetch.Result, error) {
		return artifactfetch.Result{}, errors.New("network error")
	})
	if _, err = reader.Preview(context.Background(), request); !errors.Is(err, ErrPluginReleaseUnavailable) {
		t.Fatal(err)
	}
	reader.fetcher = releaseFetcherFunc(func(context.Context, string) (artifactfetch.Result, error) {
		return artifactfetch.Result{Body: io.NopCloser(strings.NewReader(string(raw))), FinalURL: "https://different.test/plugin.json"}, nil
	})
	if _, err = reader.Preview(context.Background(), request); !errors.Is(err, ErrPluginReleaseUnavailable) {
		t.Fatal(err)
	}
}

func TestExamplePluginReleasePackage(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "protocol-plugin-release.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := parsePluginRelease(raw)
	if err != nil {
		t.Fatalf("example package is invalid: %v", err)
	}
	if got.ID != "example-images" || got.Version != "1.0.0" {
		t.Fatalf("unexpected example identity: %s@%s", got.ID, got.Version)
	}
}
