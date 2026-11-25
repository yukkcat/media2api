package controlplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

const PluginIndexSchema = "media2api.plugin-index/1"
const MaxPluginSourceEntries = 100
const MaxPluginSources = 32

type PluginSourceEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Description string `json:"description,omitempty"`
}
type PluginSourceImport struct {
	PluginID   string    `json:"plugin_id"`
	Version    string    `json:"version"`
	SHA256     string    `json:"sha256"`
	SourceURL  string    `json:"source_url"`
	ImportedAt time.Time `json:"imported_at"`
}
type PluginSource struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	URL       string               `json:"url"`
	SHA256    string               `json:"sha256"`
	Version   int64                `json:"version"`
	CheckedAt time.Time            `json:"checked_at"`
	Entries   []PluginSourceEntry  `json:"entries"`
	Imports   []PluginSourceImport `json:"imports"`
}
type PluginSourceStore interface {
	ListPluginSources(context.Context) ([]PluginSource, error)
	GetPluginSource(context.Context, string) (PluginSource, error)
	SavePluginSource(context.Context, PluginSource, int64) (PluginSource, error)
	ImportPluginSource(context.Context, PluginSource, PluginSourceEntry, ProtocolPluginValidation) (ProtocolPlugin, error)
	InstallPluginSource(context.Context, PluginSource, PluginSourceEntry, ProtocolPluginValidation) (ProtocolPlugin, error)
}
type PluginSourceReader interface {
	Index(context.Context, string) (PluginSource, error)
	PluginReleaseReader
}
type PluginSourceManager struct {
	store   PluginSourceStore
	reader  PluginSourceReader
	plugins *PluginCatalog
}

func (m *PluginSourceManager) WithPluginCatalog(catalog *PluginCatalog) *PluginSourceManager {
	m.plugins = catalog
	return m
}

func NewPluginSourceManager(store PluginSourceStore, reader PluginSourceReader) *PluginSourceManager {
	return &PluginSourceManager{store: store, reader: reader}
}
func (m *PluginSourceManager) List(ctx context.Context) ([]PluginSource, error) {
	return m.store.ListPluginSources(ctx)
}
func (m *PluginSourceManager) Add(ctx context.Context, url string) (PluginSource, error) {
	source, err := m.reader.Index(ctx, url)
	if err != nil {
		return PluginSource{}, err
	}
	return m.store.SavePluginSource(ctx, source, 0)
}
func (m *PluginSourceManager) Check(ctx context.Context, id string, expected int64) (PluginSource, error) {
	previous, err := m.store.GetPluginSource(ctx, id)
	if err != nil {
		return PluginSource{}, err
	}
	if expected < 1 || previous.Version != expected {
		return PluginSource{}, ErrTemplateVersionConflict
	}
	next, err := m.reader.Index(ctx, previous.URL)
	if err != nil {
		return PluginSource{}, err
	}
	// Reject changed bytes for a version still present in the previous snapshot.
	// The store also protects every imported version, even after index removal.
	for _, old := range previous.Entries {
		for _, entry := range next.Entries {
			if old.ID == entry.ID && old.Version == entry.Version && old.SHA256 != entry.SHA256 {
				return PluginSource{}, fmt.Errorf("%w: publish changed plugin bytes under a new version", ErrInvalidArgument)
			}
		}
	}
	return m.store.SavePluginSource(ctx, next, expected)
}
func (m *PluginSourceManager) Import(ctx context.Context, id, pluginID, version string, expected int64) (ProtocolPlugin, error) {
	source, entry, validated, err := m.validatedEntry(ctx, id, pluginID, version, expected)
	if err != nil {
		return ProtocolPlugin{}, err
	}
	return m.store.ImportPluginSource(ctx, source, entry, validated)
}

// Install fetches and validates a source package before atomically publishing
// the exact declarative version into both local runtime catalogs.
func (m *PluginSourceManager) Install(ctx context.Context, id, pluginID, version string, expected int64) (ProtocolPlugin, error) {
	source, entry, validated, err := m.validatedEntry(ctx, id, pluginID, version, expected)
	if err != nil {
		return ProtocolPlugin{}, err
	}
	return m.store.InstallPluginSource(ctx, source, entry, validated)
}

func (m *PluginSourceManager) validatedEntry(ctx context.Context, id, pluginID, version string, expected int64) (PluginSource, PluginSourceEntry, ProtocolPluginValidation, error) {
	if err := ValidateProtocolPluginIdentity(pluginID, version); err != nil {
		return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, err
	}
	source, err := m.store.GetPluginSource(ctx, id)
	if err != nil {
		return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, err
	}
	if expected < 1 || source.Version != expected {
		return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, ErrTemplateVersionConflict
	}
	for _, entry := range source.Entries {
		if entry.ID != pluginID || entry.Version != version {
			continue
		}
		if m.reader == nil {
			return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, ErrPluginReleaseUnavailable
		}
		release, err := m.reader.Preview(ctx, PluginReleaseRequest{URL: entry.URL, ExpectedSHA256: entry.SHA256})
		if err != nil {
			return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, err
		}
		if release.Plugin.ID != entry.ID || release.Plugin.Version != entry.Version || release.Plugin.Name != entry.Name {
			return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, fmt.Errorf("%w: package identity does not match source index", ErrInvalidArgument)
		}
		validated, err := ValidateProtocolPlugin(release.Plugin)
		if err != nil {
			return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, err
		}
		if validated.CodeBacked {
			if _, _, err := resolveCodePackage(validated.Input, m.plugins); err != nil {
				return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, err
			}
		}
		return source, entry, validated, nil
	}
	return PluginSource{}, PluginSourceEntry{}, ProtocolPluginValidation{}, ErrTemplateNotFound
}

// Index reads one bounded declaration index through the same restricted GitHub
// fetcher as single-file imports. It never executes code or follows redirects.
func (r *GitHubPluginReleases) Index(ctx context.Context, rawURL string) (PluginSource, error) {
	source, err := githubPluginURL(rawURL)
	if err != nil {
		return PluginSource{}, err
	}
	if r == nil || r.fetcher == nil {
		return PluginSource{}, ErrPluginReleaseUnavailable
	}
	response, err := r.fetcher.Open(ctx, source)
	if err != nil {
		return PluginSource{}, fmt.Errorf("%w: %w", ErrPluginReleaseUnavailable, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.FinalURL != source {
		return PluginSource{}, ErrPluginReleaseUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxPluginSourceIndexBytes+1))
	if err != nil {
		return PluginSource{}, ErrPluginReleaseUnavailable
	}
	return parsePluginIndex(source, raw)
}
func parsePluginIndex(source string, raw []byte) (PluginSource, error) {
	invalid := func() (PluginSource, error) {
		return PluginSource{}, fmt.Errorf("%w: expected a bounded %s index with unique versions, SHA256 and files in the same GitHub repository", ErrInvalidArgument, PluginIndexSchema)
	}
	if len(raw) == 0 || len(raw) > MaxPluginSourceIndexBytes || !utf8.Valid(raw) {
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
	var index struct {
		SchemaVersion string              `json:"schema_version"`
		Name          string              `json:"name"`
		Plugins       []PluginSourceEntry `json:"plugins"`
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&index); err != nil || index.SchemaVersion != PluginIndexSchema || strings.TrimSpace(index.Name) != index.Name || len(index.Name) == 0 || len(index.Name) > 256 || len(index.Plugins) > MaxPluginSourceEntries || index.Plugins == nil {
		return invalid()
	}
	source, err := githubPluginURL(source)
	if err != nil {
		return invalid()
	}
	repo := strings.Split(strings.TrimPrefix(source, "https://raw.githubusercontent.com/"), "/")[:2]
	seen := map[string]bool{}
	for i, entry := range index.Plugins {
		if ValidateProtocolPluginIdentity(entry.ID, entry.Version) != nil || entry.Name == "" || strings.TrimSpace(entry.Name) != entry.Name || len(entry.Name) > 256 || len(entry.Description) > 4096 || !releaseDigest.MatchString(entry.SHA256) {
			return invalid()
		}
		url, err := githubPluginURL(entry.URL)
		if err != nil {
			return invalid()
		}
		parts := strings.Split(strings.TrimPrefix(url, "https://raw.githubusercontent.com/"), "/")
		if parts[0] != repo[0] || parts[1] != repo[1] {
			return invalid()
		}
		key := entry.ID + "@" + entry.Version
		if seen[key] {
			return invalid()
		}
		seen[key] = true
		index.Plugins[i].URL = url
	}
	id := sha256.Sum256([]byte(source))
	digest := sha256.Sum256(raw)
	return PluginSource{ID: hex.EncodeToString(id[:]), Name: index.Name, URL: source, SHA256: hex.EncodeToString(digest[:]), Entries: index.Plugins, Imports: []PluginSourceImport{}}, nil
}
