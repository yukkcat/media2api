package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/routing"
)

// RoutingRepository reads only bounded Channel and Credential metadata. It
// never joins, returns, or decrypts Credential secret material.
type RoutingRepository struct {
	queries *postgresdb.Queries
}

func NewRoutingRepository(pool *pgxpool.Pool) (*RoutingRepository, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	return newRoutingRepository(postgresdb.New(pool)), nil
}

func newRoutingRepository(queries *postgresdb.Queries) *RoutingRepository {
	return &RoutingRepository{queries: queries}
}

func (repository *RoutingRepository) ListChannelCandidates(
	ctx context.Context,
	query routing.ChannelCandidateQuery,
) ([]routing.ChannelCandidate, error) {
	if repository == nil || repository.queries == nil {
		return nil, fmt.Errorf("PostgreSQL Routing Repository is not configured")
	}
	if strings.TrimSpace(query.TenantID) == "" || strings.TrimSpace(query.ModelRevisionID) == "" {
		return nil, fmt.Errorf("Tenant and Model Revision identities are required")
	}
	if err := validateRoutingReadLimit(query.Limit); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ResolveRoutingChannelCandidates(ctx, postgresdb.ResolveRoutingChannelCandidatesParams{
		TargetChannelID: query.TargetChannelID,
		TenantID:        query.TenantID,
		ModelRevisionID: query.ModelRevisionID,
		CandidateLimit:  int32(query.Limit),
	})
	if err != nil {
		return nil, translateExecutionDatabaseError("resolve Routing Channel candidates", err)
	}
	result := make([]routing.ChannelCandidate, len(rows))
	for index, row := range rows {
		capabilities, err := decodeCapabilities(row.ModelCapabilities)
		if err != nil {
			return nil, err
		}
		var policy *media.ImageRuleSnapshot
		if row.ImageRuleVersion > 0 {
			policy = &media.ImageRuleSnapshot{Version: row.ImageRuleVersion}
			if err := json.Unmarshal(row.ImageRules, &policy.Rules); err != nil {
				return nil, err
			}
			if err := media.ValidateImageRules(policy.Rules); err != nil {
				return nil, err
			}
		}
		var responseRules provider.ResponseRules
		var processingPolicy channelpolicy.Policy
		if err := json.Unmarshal(row.ProcessingPolicy, &processingPolicy); err != nil {
			return nil, err
		}
		if err := processingPolicy.Validate(); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(row.ResponseRules, &responseRules); err != nil {
			return nil, err
		}
		if err := responseRules.Validate(); err != nil {
			return nil, err
		}
		result[index] = routing.ChannelCandidate{
			ProcessingPolicy: processingPolicy,
			ResponseRules:    responseRules,
			ImageRules:       policy, ModelCapabilities: &capabilities,
			Protocol:         row.Protocol,
			ChannelID:        row.ChannelID,
			UpstreamModelID:  row.UpstreamModelID,
			AdapterRevision:  row.AdapterRevision,
			TemplateRevision: row.TemplateRevision,
			Priority:         int(row.RoutePriority),
			Weight:           int(row.RouteWeight),

			MaxChannelRemoteOperations: int(row.MaxChannelRemoteOperations),
		}
	}
	return result, nil
}

func (repository *RoutingRepository) ListCredentialCandidates(
	ctx context.Context,
	query routing.CredentialCandidateQuery,
) ([]routing.CredentialCandidate, error) {
	if repository == nil || repository.queries == nil {
		return nil, fmt.Errorf("PostgreSQL Routing Repository is not configured")
	}
	if strings.TrimSpace(query.TenantID) == "" || strings.TrimSpace(query.ChannelID) == "" {
		return nil, fmt.Errorf("Tenant and Channel identities are required")
	}
	if err := validateRoutingReadLimit(query.Limit); err != nil {
		return nil, err
	}
	rows, err := repository.queries.ResolveRoutingCredentialCandidates(ctx, postgresdb.ResolveRoutingCredentialCandidatesParams{
		TenantID:       query.TenantID,
		ChannelID:      query.ChannelID,
		CandidateLimit: int32(query.Limit),
	})
	if err != nil {
		return nil, translateExecutionDatabaseError("resolve Routing Credential candidates", err)
	}
	result := make([]routing.CredentialCandidate, len(rows))
	for index, row := range rows {
		result[index] = routing.CredentialCandidate{
			ID: row,
		}
	}
	return result, nil
}

func validateRoutingReadLimit(limit int) error {
	if limit < 1 || limit > routing.MaxCandidates+1 {
		return fmt.Errorf("PostgreSQL Routing candidate read limit must be between 1 and %d", routing.MaxCandidates+1)
	}
	return nil
}

var _ routing.CandidateRepository = (*RoutingRepository)(nil)
