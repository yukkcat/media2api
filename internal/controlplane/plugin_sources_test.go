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
)

const sourceTestURL = "https://raw.githubusercontent.com/owner/repo/main/index.json"
const sourcePackageURL = "https://raw.githubusercontent.com/owner/repo/main/plugin.json"

func sourceIndexJSON(t *testing.T, entries []PluginSourceEntry) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"schema_version": PluginIndexSchema, "name": "Test plugins", "plugins": entries})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func sourceTestEntry(raw []byte) PluginSourceEntry {
	digest := sha256.Sum256(raw)
	return PluginSourceEntry{ID: "my-images", Name: "My Images", Version: "1.0.0", URL: sourcePackageURL, SHA256: hex.EncodeToString(digest[:])}
}
func TestParsePluginIndex(t *testing.T) {
	entry := sourceTestEntry(releaseJSON(t))
	entry.URL = "https://github.com/owner/repo/blob/main/plugin.json"
	raw := sourceIndexJSON(t, []PluginSourceEntry{entry})
	source, err := parsePluginIndex(sourceTestURL, raw)
	if err != nil || len(source.Entries) != 1 || source.Entries[0].URL != sourcePackageURL || len(source.ID) != 64 || len(source.SHA256) != 64 {
		t.Fatalf("index=%+v err=%v", source, err)
	}
	for name, bad := range map[string][]byte{
		"schema":            []byte(strings.Replace(string(raw), PluginIndexSchema, "unknown", 1)),
		"unknown":           []byte(strings.Replace(string(raw), "{", `{"executable":"run.sh",`, 1)),
		"duplicate-key":     []byte(strings.Replace(string(raw), "{", `{"name":"duplicate",`, 1)),
		"cross-repo":        []byte(strings.Replace(string(raw), "/owner/repo/", "/other/repo/", 1)),
		"invalid-hash":      []byte(strings.Replace(string(raw), entry.SHA256, "bad", 1)),
		"invalid-version":   []byte(strings.Replace(string(raw), "1.0.0", "latest", 1)),
		"duplicate-version": sourceIndexJSON(t, []PluginSourceEntry{entry, entry}),
		"missing-entries":   sourceIndexJSON(t, nil),
		"oversize":          []byte(strings.Repeat(" ", MaxPluginReleaseBytes+1)),
		"trailing":          append(append([]byte{}, raw...), []byte(`{}`)...),
		"utf8":              {255},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parsePluginIndex(sourceTestURL, bad); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("invalid index accepted: %v", err)
			}
		})
	}
	if _, err := parsePluginIndex(sourceTestURL, sourceIndexJSON(t, []PluginSourceEntry{})); err != nil {
		t.Fatalf("empty catalog: %v", err)
	}
}

type sourceStoreStub struct {
	source         PluginSource
	saves, imports int
	installs       int
	expected       int64
	imported       ProtocolPluginValidation
}

func (s *sourceStoreStub) ListPluginSources(context.Context) ([]PluginSource, error) {
	return []PluginSource{s.source}, nil
}
func (s *sourceStoreStub) GetPluginSource(context.Context, string) (PluginSource, error) {
	return s.source, nil
}
func (s *sourceStoreStub) SavePluginSource(_ context.Context, source PluginSource, expected int64) (PluginSource, error) {
	s.saves++
	s.expected = expected
	source.Version = expected + 1
	s.source = source
	return source, nil
}
func (s *sourceStoreStub) ImportPluginSource(_ context.Context, source PluginSource, entry PluginSourceEntry, validated ProtocolPluginValidation) (ProtocolPlugin, error) {
	s.imports++
	s.imported = validated
	return ProtocolPlugin{ID: entry.ID, Version: entry.Version, Status: "DRAFT"}, nil
}
func (s *sourceStoreStub) InstallPluginSource(_ context.Context, source PluginSource, entry PluginSourceEntry, validated ProtocolPluginValidation) (ProtocolPlugin, error) {
	s.installs++
	s.imported = validated
	return ProtocolPlugin{ID: entry.ID, Version: entry.Version, Status: "PUBLISHED"}, nil
}

func TestPluginSourceCheckAndImportAreExplicitAndValidateSnapshot(t *testing.T) {
	ctx := context.Background()
	packageBytes := releaseJSON(t)
	indexBytes := sourceIndexJSON(t, []PluginSourceEntry{sourceTestEntry(packageBytes)})
	calls := 0
	var networkError error
	reader := &GitHubPluginReleases{fetcher: releaseFetcherFunc(func(_ context.Context, url string) (artifactfetch.Result, error) {
		calls++
		if networkError != nil {
			return artifactfetch.Result{}, networkError
		}
		body := indexBytes
		if url == sourcePackageURL {
			body = packageBytes
		}
		return artifactfetch.Result{Body: io.NopCloser(strings.NewReader(string(body))), FinalURL: url}, nil
	})}
	store := &sourceStoreStub{}
	manager := NewPluginSourceManager(store, reader)
	source, err := manager.Add(ctx, sourceTestURL)
	if err != nil || store.saves != 1 || store.imports != 0 || source.Version != 1 {
		t.Fatalf("add=%+v err=%v", source, err)
	}
	if _, err = manager.Check(ctx, source.ID, 0); !errors.Is(err, ErrTemplateVersionConflict) || calls != 1 {
		t.Fatalf("stale check fetched: %d %v", calls, err)
	}
	if _, err = manager.Import(ctx, source.ID, "my-images", "1.0.0", 2); !errors.Is(err, ErrTemplateVersionConflict) || calls != 1 {
		t.Fatalf("stale import fetched: %d %v", calls, err)
	}
	if _, err = manager.Import(ctx, source.ID, "my-images", "2.0.0", 1); !errors.Is(err, ErrTemplateNotFound) || calls != 1 {
		t.Fatalf("missing version fetched: %d %v", calls, err)
	}
	plugin, err := manager.Import(ctx, source.ID, "my-images", "1.0.0", 1)
	if err != nil || plugin.Status != "DRAFT" || store.imports != 1 || store.imported.RuntimeRevision == "" {
		t.Fatalf("import=%+v err=%v", plugin, err)
	}
	// Remote bytes changed without a new advertised checksum: import refuses them.
	packageBytes = append(packageBytes, ' ')
	if _, err = manager.Import(ctx, source.ID, "my-images", "1.0.0", 1); !errors.Is(err, ErrInvalidArgument) || store.imports != 1 {
		t.Fatalf("checksum mismatch imported: %v", err)
	}
	// Changed bytes under an advertised existing version cannot replace snapshot.
	indexBytes = sourceIndexJSON(t, []PluginSourceEntry{sourceTestEntry(packageBytes)})
	if _, err = manager.Check(ctx, source.ID, 1); !errors.Is(err, ErrInvalidArgument) || store.saves != 1 {
		t.Fatalf("rewritten version accepted: %v", err)
	}
	networkError = errors.New("network unavailable")
	if _, err = manager.Check(ctx, source.ID, 1); !errors.Is(err, ErrPluginReleaseUnavailable) || store.saves != 1 || store.source.Version != 1 {
		t.Fatalf("failed check altered snapshot: %v", err)
	}
	networkError = nil
	packageBytes = releaseJSON(t)
	indexBytes = sourceIndexJSON(t, []PluginSourceEntry{sourceTestEntry(packageBytes)})
	if _, err = manager.Check(ctx, source.ID, 1); err != nil || store.expected != 1 || store.source.Version != 2 {
		t.Fatalf("check=%v", err)
	}
}

func TestPluginSourceInstallValidatesAndPublishesVerifiedSnapshot(t *testing.T) {
	ctx := context.Background()
	packageBytes := releaseJSON(t)
	indexBytes := sourceIndexJSON(t, []PluginSourceEntry{sourceTestEntry(packageBytes)})
	var packageReads int
	reader := &GitHubPluginReleases{fetcher: releaseFetcherFunc(func(_ context.Context, url string) (artifactfetch.Result, error) {
		body := indexBytes
		if url == sourcePackageURL {
			packageReads++
			body = packageBytes
		}
		return artifactfetch.Result{Body: io.NopCloser(strings.NewReader(string(body))), FinalURL: url}, nil
	})}
	store := &sourceStoreStub{}
	manager := NewPluginSourceManager(store, reader)
	source, err := manager.Add(ctx, sourceTestURL)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := manager.Install(ctx, source.ID, "my-images", "1.0.0", source.Version)
	if err != nil || installed.Status != "PUBLISHED" || store.installs != 1 || store.imports != 0 || packageReads != 1 {
		t.Fatalf("install=%+v installs=%d imports=%d packageReads=%d err=%v", installed, store.installs, store.imports, packageReads, err)
	}
	if _, err = manager.Install(ctx, source.ID, "my-images", "1.0.0", source.Version+1); !errors.Is(err, ErrTemplateVersionConflict) || packageReads != 1 {
		t.Fatalf("stale install downloaded package: reads=%d err=%v", packageReads, err)
	}
	packageBytes = append(packageBytes, ' ')
	if _, err = manager.Install(ctx, source.ID, "my-images", "1.0.0", source.Version); !errors.Is(err, ErrInvalidArgument) || store.installs != 1 {
		t.Fatalf("invalid package installed: installs=%d err=%v", store.installs, err)
	}
}

func TestPluginSourceImportRejectsIndexIdentityMismatch(t *testing.T) {
	for _, field := range []string{"id", "name", "version"} {
		t.Run(field, func(t *testing.T) {
			raw := releaseJSON(t)
			entry := sourceTestEntry(raw)
			switch field {
			case "id":
				entry.ID = "other-images"
			case "name":
				entry.Name = "Other Images"
			case "version":
				entry.Version = "2.0.0"
			}
			store := &sourceStoreStub{source: PluginSource{Version: 1, Entries: []PluginSourceEntry{entry}}}
			reader := &GitHubPluginReleases{fetcher: releaseFetcherFunc(func(_ context.Context, url string) (artifactfetch.Result, error) {
				return artifactfetch.Result{Body: io.NopCloser(strings.NewReader(string(raw))), FinalURL: url}, nil
			})}
			_, err := NewPluginSourceManager(store, reader).Import(context.Background(), "source", entry.ID, entry.Version, 1)
			if !errors.Is(err, ErrInvalidArgument) || store.imports != 0 {
				t.Fatalf("identity mismatch imported: %v", err)
			}
		})
	}
}

func TestPluginSourceIndexRejectsRedirectsAndMissingFetcher(t *testing.T) {
	reader := &GitHubPluginReleases{}
	if _, err := reader.Index(context.Background(), sourceTestURL); !errors.Is(err, ErrPluginReleaseUnavailable) {
		t.Fatal(err)
	}
	reader.fetcher = releaseFetcherFunc(func(context.Context, string) (artifactfetch.Result, error) {
		return artifactfetch.Result{Body: io.NopCloser(strings.NewReader("{}")), FinalURL: "https://other.test/index.json"}, nil
	})
	if _, err := reader.Index(context.Background(), sourceTestURL); !errors.Is(err, ErrPluginReleaseUnavailable) {
		t.Fatal(err)
	}
}

func TestExamplePluginSourceIndex(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "examples", "protocol-plugin-index.json"))
	if err != nil {
		t.Fatal(err)
	}
	source, err := parsePluginIndex("https://raw.githubusercontent.com/yukkcat/media2api/main/examples/protocol-plugin-index.json", raw)
	if err != nil {
		t.Fatal(err)
	}
	packageBytes, err := os.ReadFile(filepath.Join("..", "..", "examples", "protocol-plugin-release.json"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(packageBytes)
	if len(source.Entries) != 1 || source.Entries[0].SHA256 != hex.EncodeToString(digest[:]) {
		t.Fatal("example checksum must match actual package bytes")
	}
}
