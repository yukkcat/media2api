package postgres

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider/secrets"
)

type ModelDiscoveryResolver struct {
	queries          providerCredentialQueries
	keyring          *secrets.Keyring
	geminiAPIVersion string
}

// NewModelDiscoveryResolver shares the provider construction defaults used by
// generation; a saved credential's API version still takes precedence.
func NewModelDiscoveryResolver(pool *pgxpool.Pool, config ProviderResolverConfig) (*ModelDiscoveryResolver, error) {
	if pool == nil {
		return nil, controlplane.ErrModelDiscoveryUnavailable
	}
	return newModelDiscoveryResolver(postgresdb.New(pool), config)
}

func newModelDiscoveryResolver(queries providerCredentialQueries, config ProviderResolverConfig) (*ModelDiscoveryResolver, error) {
	if queries == nil {
		return nil, controlplane.ErrModelDiscoveryUnavailable
	}
	return &ModelDiscoveryResolver{
		queries:          queries,
		keyring:          config.Keyring,
		geminiAPIVersion: strings.Trim(strings.TrimSpace(config.GeminiAPIVersion), "/"),
	}, nil
}

func (resolver *ModelDiscoveryResolver) ResolveModelDiscovery(ctx context.Context, request controlplane.ModelDiscoveryRequest) (controlplane.ModelDiscoveryTarget, error) {
	if resolver == nil || resolver.queries == nil || resolver.keyring == nil {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnavailable
	}
	row, err := resolver.queries.ResolveProviderCredential(ctx, postgresdb.ResolveProviderCredentialParams{TenantID: request.TenantID, ChannelID: request.ChannelID, CredentialID: request.CredentialID})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrCredentialNotFound
	}
	if err != nil {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnavailable
	}
	if row.ChannelTenantID != request.TenantID || row.CredentialTenantID != request.TenantID || row.ChannelID != request.ChannelID || row.CredentialChannelID != request.ChannelID || row.CredentialID != request.CredentialID {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrCredentialNotFound
	}
	if row.ChannelStatus != "ACTIVE" || row.CredentialStatus != "ACTIVE" {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryDisabled
	}
	if row.Protocol != "OPENAI" && row.Protocol != "MEDIA2API" && row.Protocol != "GEMINI" {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnsupported
	}
	if row.KeyVersion == nil || len(row.SecretEnvelope) == 0 {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnavailable
	}
	plaintext, err := resolver.keyring.Open(strings.TrimSpace(*row.KeyVersion), row.SecretEnvelope, credentialAssociatedData(request.TenantID, request.ChannelID, request.CredentialID))
	if err != nil {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnavailable
	}
	material, err := parseCredentialMaterial(plaintext)
	zeroBytes(plaintext)
	if err != nil {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnavailable
	}
	if material.APIKey == "" && material.Headers.Get("Authorization") == "" && (row.Protocol != "GEMINI" || material.Headers.Get("x-goog-api-key") == "") {
		return controlplane.ModelDiscoveryTarget{}, controlplane.ErrModelDiscoveryUnavailable
	}
	target := controlplane.ModelDiscoveryTarget{Protocol: row.Protocol, APIKey: material.APIKey, Headers: material.Headers, APIVersion: firstNonEmpty(material.APIVersion, resolver.geminiAPIVersion)}
	if row.BaseUrl != nil {
		target.BaseURL = strings.TrimSpace(*row.BaseUrl)
	}
	return target, nil
}
