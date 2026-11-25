package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/egress"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/httpx"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

const (
	defaultProviderMaxInputBytes  = 64 << 20
	defaultProviderMaxOutputBytes = 64 << 20
	maxCredentialHeaderCount      = 64
	maxCredentialHeaderNameBytes  = 256
	maxCredentialHeaderValueBytes = 32 << 10
	maxCredentialAPIKeyBytes      = 16 << 10
)

// These headers are owned by the gateway or by net/http. Allowing credential
// material to set them would let a channel bypass the fixed Attempt identity,
// alter request framing, or forward credentials across a redirect/proxy hop.
var protectedCredentialHeaders = map[string]struct{}{
	"accept":              {},
	"connection":          {},
	"content-length":      {},
	"content-type":        {},
	"host":                {},
	"idempotency-key":     {},
	"keep-alive":          {},
	"proxy-authenticate":  {},
	"proxy-authorization": {},
	"proxy-connection":    {},
	"te":                  {},
	"trailer":             {},
	"transfer-encoding":   {},
	"upgrade":             {},
}

// ProviderResolverConfig contains process-local provider construction
// settings. Keyring may be nil during a deliberate unconfigured deployment;
// Resolve then fails closed with provider.ErrExecutorUnavailable.
type ProviderResolverConfig struct {
	Keyring       *secrets.Keyring
	HTTP          *httpx.Client
	InputResolver provider.InputResolver
	ProgressSink  provider.ProgressSink
	// Catalog must contain the exact revisions used by both routing and
	// execution. When omitted, the immutable built-in catalog is used.
	Catalog          providerbuiltin.RevisionCatalog
	MaxInputBytes    int64
	MaxOutputBytes   int64
	GeminiAPIVersion string
	Egress           *egress.Factory
}

// ProviderResolver loads the fixed Channel/Credential selected by an
// Attempt. It never performs route selection and never stores decrypted
// credential material after Resolve returns.
type ProviderResolver struct {
	queries          providerCredentialQueries
	catalog          providerbuiltin.RevisionCatalog
	keyring          *secrets.Keyring
	http             *httpx.Client
	inputResolver    provider.InputResolver
	progressSink     provider.ProgressSink
	maxInputBytes    int64
	maxOutputBytes   int64
	geminiAPIVersion string
	egress           *egress.Factory
}

type providerCredentialQueries interface {
	ResolveProviderCredential(context.Context, postgresdb.ResolveProviderCredentialParams) (postgresdb.ResolveProviderCredentialRow, error)
}

// NewProviderResolver creates a resolver backed by PostgreSQL. A shared HTTP
// client can be supplied so all provider adapters use one bounded connection
// pool; when omitted, a bounded client is created here.
func NewProviderResolver(pool *pgxpool.Pool, config ProviderResolverConfig) (*ProviderResolver, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return newProviderResolver(postgresdb.New(pool), config)
}

func newProviderResolver(queries providerCredentialQueries, config ProviderResolverConfig) (*ProviderResolver, error) {
	if queries == nil {
		return nil, fmt.Errorf("provider credential queries are required")
	}
	if config.MaxInputBytes == 0 {
		config.MaxInputBytes = defaultProviderMaxInputBytes
	}
	if config.MaxOutputBytes == 0 {
		config.MaxOutputBytes = defaultProviderMaxOutputBytes
	}
	if config.MaxInputBytes < 1 || config.MaxOutputBytes < 1 {
		return nil, fmt.Errorf("provider byte limits must be positive")
	}
	if config.HTTP == nil {
		client, err := httpx.New(httpx.Config{
			MaxRequestBytes:  config.MaxInputBytes,
			MaxResponseBytes: config.MaxOutputBytes,
			UserAgent:        "media2api/provider",
			Egress:           config.Egress,
		})
		if err != nil {
			return nil, fmt.Errorf("build provider HTTP client: %w", err)
		}
		config.HTTP = client
	}
	catalog := config.Catalog
	if catalog == nil {
		catalog = providerbuiltin.DefaultCatalog()
	}
	return &ProviderResolver{
		queries:          queries,
		catalog:          catalog,
		keyring:          config.Keyring,
		http:             config.HTTP,
		inputResolver:    config.InputResolver,
		progressSink:     config.ProgressSink,
		maxInputBytes:    config.MaxInputBytes,
		maxOutputBytes:   config.MaxOutputBytes,
		geminiAPIVersion: strings.Trim(strings.TrimSpace(config.GeminiAPIVersion), "/"),
		egress:           config.Egress,
	}, nil
}

// Resolve implements the legacy provider.ExecutorResolver as a Submit-safe
// entry point. Disabled Channels or Credentials are always rejected here.
func (resolver *ProviderResolver) Resolve(ctx context.Context, snapshot provider.ExecutionSnapshot) (provider.Executor, error) {
	return resolver.ResolveFor(ctx, provider.ResolutionRequest{
		Purpose:   provider.ResolutionSubmit,
		Execution: snapshot,
	})
}

// ResolveFor implements provider.PurposeAwareExecutorResolver. Every error is
// intentionally safe to pass through Worker logs: no query values, envelope
// bytes, or decrypted credential content are included.
func (resolver *ProviderResolver) ResolveFor(ctx context.Context, request provider.ResolutionRequest) (provider.Executor, error) {
	if resolver == nil {
		return nil, unavailable("resolver is nil")
	}
	if ctx == nil {
		return nil, unavailable("context is nil")
	}
	if err := request.Validate(); err != nil {
		return nil, unavailable("provider resolution request is invalid")
	}
	snapshot := request.Execution
	revision, found := resolver.catalog.Resolve(snapshot)
	if !found {
		return nil, unavailable("provider adapter revision is not deployed")
	}
	if revision.Implementation == providerbuiltin.ImplementationFake {
		return nil, unavailable("provider adapter revision has no production executor")
	}
	if resolver.keyring == nil {
		return nil, unavailable("provider master key is not configured")
	}
	row, err := resolver.queries.ResolveProviderCredential(ctx, postgresdb.ResolveProviderCredentialParams{
		TenantID:     snapshot.TenantID,
		ChannelID:    snapshot.ChannelID,
		CredentialID: snapshot.CredentialID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, unavailable("provider credential was not found")
	}
	if err != nil {
		return nil, unavailable("provider credential lookup failed")
	}
	if err := validateCredentialRow(row, snapshot, request.Purpose); err != nil {
		return nil, unavailable("provider credential is not usable")
	}
	if row.KeyVersion == nil || strings.TrimSpace(*row.KeyVersion) == "" || len(row.SecretEnvelope) == 0 {
		return nil, unavailable("provider credential secret is not configured")
	}
	associatedData := credentialAssociatedData(snapshot.TenantID, snapshot.ChannelID, snapshot.CredentialID)
	plaintext, err := resolver.keyring.Open(strings.TrimSpace(*row.KeyVersion), row.SecretEnvelope, associatedData)
	if err != nil {
		return nil, unavailable("provider credential secret cannot be opened")
	}
	material, parseErr := parseCredentialMaterial(plaintext)
	zeroBytes(plaintext)
	if parseErr != nil {
		return nil, unavailable("provider credential secret has an invalid format")
	}

	baseURL := ""
	if row.BaseUrl != nil {
		baseURL = strings.TrimSpace(*row.BaseUrl)
	}
	if revision.Factory == nil {
		return nil, unavailable("provider adapter revision has no configured executor")
	}
	if revision.Authenticate == nil || !revision.Authenticate(material.APIKey, material.Headers) {
		return nil, unavailable("provider credential has no usable authentication")
	}
	executor, err := revision.NewExecutor(providerbuiltin.ExecutorConfig{
		ProgressSink:     resolver.progressSink,
		BaseURL:          baseURL,
		APIKey:           material.APIKey,
		Signing:          material.Signing,
		Headers:          material.Headers,
		APIVersion:       firstNonEmpty(material.APIVersion, resolver.geminiAPIVersion),
		PollPathTemplate: material.PollPathTemplate,
		PollMethod:       material.PollMethod,
		CancelPath:       material.CancelPath,
		CancelMethod:     material.CancelMethod,
		HTTP:             resolver.http,
		InputResolver:    resolver.inputResolver,
		MaxInputBytes:    resolver.maxInputBytes,
		MaxOutputBytes:   resolver.maxOutputBytes,
		Egress:           resolver.egress,
	})
	if err != nil {
		return nil, unavailable("provider adapter configuration is invalid")
	}
	return executor, nil
}

func validateCredentialRow(row postgresdb.ResolveProviderCredentialRow, snapshot provider.ExecutionSnapshot, purpose provider.ResolutionPurpose) error {
	if row.ChannelID != snapshot.ChannelID || row.CredentialID != snapshot.CredentialID ||
		row.CredentialChannelID != snapshot.ChannelID || row.ChannelTenantID != snapshot.TenantID ||
		row.CredentialTenantID != snapshot.TenantID {
		return errors.New("provider credential identity does not match the Attempt")
	}
	if snapshot.Protocol != "" && !strings.EqualFold(strings.TrimSpace(row.Protocol), strings.TrimSpace(snapshot.Protocol)) {
		return errors.New("provider protocol changed after Attempt preparation")
	}
	if purpose == provider.ResolutionSubmit {
		if row.ChannelStatus != "ACTIVE" || row.CredentialStatus != "ACTIVE" {
			return errors.New("provider channel or credential is disabled for Submit")
		}
		return nil
	}
	if row.ChannelStatus != "ACTIVE" && row.ChannelStatus != "DISABLED" {
		return errors.New("provider channel status is invalid")
	}
	if row.CredentialStatus != "ACTIVE" && row.CredentialStatus != "DISABLED" {
		return errors.New("provider credential status is invalid")
	}
	return nil
}

type credentialMaterial struct {
	Signing          *provider.SigningCredentials
	APIKey           string
	Headers          http.Header
	APIVersion       string
	PollPathTemplate string
	PollMethod       string
	CancelPath       string
	CancelMethod     string
}

func parseCredentialMaterial(plaintext []byte) (credentialMaterial, error) {
	trimmed := strings.TrimSpace(string(plaintext))
	if trimmed == "" || len(trimmed) > maxCredentialAPIKeyBytes {
		return credentialMaterial{}, errors.New("credential material is empty or too large")
	}
	if !strings.HasPrefix(trimmed, "{") {
		if strings.ContainsAny(trimmed, "\r\n") {
			return credentialMaterial{}, errors.New("raw credential contains a newline")
		}
		return credentialMaterial{APIKey: trimmed}, nil
	}
	var document struct {
		AccessKeyID      string            `json:"access_key_id"`
		SecretAccessKey  string            `json:"secret_access_key"`
		SessionToken     string            `json:"session_token"`
		APIKey           string            `json:"api_key"`
		APIKeyCamel      string            `json:"apiKey"`
		Headers          map[string]string `json:"headers"`
		APIVersion       string            `json:"api_version"`
		PollPathTemplate string            `json:"poll_path"`
		PollMethod       string            `json:"poll_method"`
		CancelPath       string            `json:"cancel_path"`
		CancelMethod     string            `json:"cancel_method"`
	}
	if err := json.Unmarshal([]byte(trimmed), &document); err != nil {
		return credentialMaterial{}, errors.New("credential material is not valid JSON")
	}
	if document.APIKey == "" {
		document.APIKey = document.APIKeyCamel
	}
	if len(document.Headers) > maxCredentialHeaderCount {
		return credentialMaterial{}, errors.New("too many credential headers")
	}
	headers := make(http.Header, len(document.Headers))
	for name, value := range document.Headers {
		name = strings.TrimSpace(name)
		canonicalName := http.CanonicalHeaderKey(name)
		if name == "" || canonicalName == "" || len(name) > maxCredentialHeaderNameBytes || !validCredentialHeaderName(name) || value == "" || len(value) > maxCredentialHeaderValueBytes || strings.ContainsAny(value, "\r\n") {
			return credentialMaterial{}, errors.New("credential header is invalid")
		}
		if _, protected := protectedCredentialHeaders[strings.ToLower(name)]; protected {
			return credentialMaterial{}, fmt.Errorf("credential header %q is reserved", canonicalName)
		}
		headers.Set(canonicalName, value)
	}
	if document.APIKey != "" && (len(document.APIKey) > maxCredentialAPIKeyBytes || strings.ContainsAny(document.APIKey, "\r\n")) {
		return credentialMaterial{}, errors.New("credential API key is invalid")
	}
	var signing *provider.SigningCredentials
	if document.AccessKeyID != "" || document.SecretAccessKey != "" || document.SessionToken != "" {
		for _, value := range []string{document.AccessKeyID, document.SecretAccessKey, document.SessionToken} {
			if strings.ContainsAny(value, "\r\n") || len(value) > maxCredentialAPIKeyBytes {
				return credentialMaterial{}, errors.New("invalid signing credential")
			}
		}
		if strings.TrimSpace(document.AccessKeyID) == "" || strings.TrimSpace(document.SecretAccessKey) == "" {
			return credentialMaterial{}, errors.New("incomplete signing credential")
		}
		signing = &provider.SigningCredentials{AccessKeyID: strings.TrimSpace(document.AccessKeyID), SecretAccessKey: strings.TrimSpace(document.SecretAccessKey), SessionToken: document.SessionToken}
	}
	return credentialMaterial{
		Signing:          signing,
		APIKey:           strings.TrimSpace(document.APIKey),
		Headers:          headers,
		APIVersion:       strings.TrimSpace(document.APIVersion),
		PollPathTemplate: strings.TrimSpace(document.PollPathTemplate),
		PollMethod:       strings.TrimSpace(document.PollMethod),
		CancelPath:       strings.TrimSpace(document.CancelPath),
		CancelMethod:     strings.TrimSpace(document.CancelMethod),
	}, nil
}

func validCredentialHeaderName(value string) bool {
	for _, character := range value {
		if character > 0x7f || !isHeaderTokenByte(byte(character)) {
			return false
		}
	}
	return value != ""
}

func isHeaderTokenByte(value byte) bool {
	if value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value >= '0' && value <= '9' {
		return true
	}
	return strings.ContainsRune("!#$%&'*+-.^_`|~", rune(value))
}

func credentialAssociatedData(tenantID, channelID, credentialID string) []byte {
	// IDs are database ULIDs and cannot contain NUL, making this unambiguous.
	return []byte(tenantID + "\x00" + channelID + "\x00" + credentialID)
}

func unavailable(reason string) error {
	if reason == "" {
		return provider.ErrExecutorUnavailable
	}
	return fmt.Errorf("%w: %s", provider.ErrExecutorUnavailable, reason)
}

func zeroBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

var _ provider.ExecutorResolver = (*ProviderResolver)(nil)
var _ provider.PurposeAwareExecutorResolver = (*ProviderResolver)(nil)
