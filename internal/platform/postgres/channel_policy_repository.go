package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *OperatorRepository) GetChannelPolicy(ctx context.Context, tenant, channel string) (controlplane.ChannelPolicy, error) {
	// The lock also gives the combined view a consistent set of rule versions.
	return providerStatusTransaction(ctx, repository, func(ctx context.Context, q *postgresdb.Queries) (controlplane.ChannelPolicy, error) {
		if err := lockPolicyChannel(ctx, q, tenant, channel); err != nil {
			return controlplane.ChannelPolicy{}, err
		}
		return readChannelPolicy(ctx, q, tenant, channel)
	})
}

func lockPolicyChannel(ctx context.Context, q *postgresdb.Queries, tenant, channel string) error {
	_, err := q.LockOperatorChannelConfig(ctx, postgresdb.LockOperatorChannelConfigParams{TenantID: tenant, ID: channel})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ErrChannelNotFound
	}
	return err
}

func readChannelPolicy(ctx context.Context, q *postgresdb.Queries, tenant, channel string) (controlplane.ChannelPolicy, error) {
	row, err := q.GetChannelPolicy(ctx, postgresdb.GetChannelPolicyParams{TenantID: tenant, ChannelID: channel})
	if errors.Is(err, pgx.ErrNoRows) {
		return controlplane.ChannelPolicy{}, controlplane.ErrChannelNotFound
	}
	if err != nil {
		return controlplane.ChannelPolicy{}, err
	}
	result := controlplane.ChannelPolicy{Version: row.PolicyVersion}
	if err = json.Unmarshal(row.ProcessingPolicy, &result.Policy); err != nil {
		return result, err
	}
	if err = result.Policy.Validate(); err != nil {
		return result, err
	}
	if result.ImageRules, err = readChannelImageRules(ctx, q, tenant, channel); err != nil {
		return result, err
	}
	result.ResponseRules, err = readChannelResponseRules(ctx, q, tenant, channel)
	return result, err
}

func (repository *OperatorRepository) SaveChannelPolicy(ctx context.Context, request controlplane.ChannelPolicyUpdate) (controlplane.ChannelPolicy, error) {
	if err := request.Validate(); err != nil {
		return controlplane.ChannelPolicy{}, fmt.Errorf("%w: %w", controlplane.ErrInvalidArgument, err)
	}
	return providerStatusTransaction(ctx, repository, func(ctx context.Context, q *postgresdb.Queries) (controlplane.ChannelPolicy, error) {
		if err := lockPolicyChannel(ctx, q, request.TenantID, request.ChannelID); err != nil {
			return controlplane.ChannelPolicy{}, err
		}
		current, err := readChannelPolicy(ctx, q, request.TenantID, request.ChannelID)
		if err != nil {
			return current, err
		}
		if current.Version != request.ExpectedVersion || current.Version == math.MaxInt64 ||
			request.ImageRules != nil && (current.ImageRules.Version != *request.ExpectedImageRulesVersion || current.ImageRules.Version == math.MaxInt64) ||
			request.ResponseRules != nil && (current.ResponseRules.Version != *request.ExpectedResponseRulesVersion || current.ResponseRules.Version == math.MaxInt64) {
			return current, controlplane.ErrChannelVersionConflict
		}
		next := current.Policy.Clone()
		if request.Media != nil {
			if id := request.Media.StorageProfileID; id != "" {
				if _, err := q.LockChannelOutputProfile(ctx, postgresdb.LockChannelOutputProfileParams{ID: id}); errors.Is(err, pgx.ErrNoRows) {
					return current, fmt.Errorf("%w: selected storage profile must exist and have configured credentials", controlplane.ErrInvalidArgument)
				} else if err != nil {
					return current, err
				}
			}
			next.Media = *request.Media
		}
		if request.Request != nil {
			next.Request = *request.Request
		}
		if request.Errors != nil {
			next.Errors = *request.Errors
		}
		if err = next.Validate(); err != nil {
			return current, fmt.Errorf("%w: %w", controlplane.ErrInvalidArgument, err)
		}
		changed := !reflect.DeepEqual(next, current.Policy)
		if request.ImageRules != nil && !jsonEqual(current.ImageRules.Rules, *request.ImageRules) {
			raw, err := json.Marshal(*request.ImageRules)
			if err != nil {
				return current, err
			}
			if err = q.InsertChannelImageRules(ctx, postgresdb.InsertChannelImageRulesParams{TenantID: request.TenantID, ChannelID: request.ChannelID, Version: current.ImageRules.Version + 1, Rules: raw}); err != nil {
				return current, err
			}
			changed = true
		}
		if request.ResponseRules != nil && current.ResponseRules.Rules != *request.ResponseRules {
			raw, err := json.Marshal(*request.ResponseRules)
			if err != nil {
				return current, err
			}
			if err = q.UpdateChannelResponseRules(ctx, postgresdb.UpdateChannelResponseRulesParams{TenantID: request.TenantID, ChannelID: request.ChannelID, ResponseRules: raw}); err != nil {
				return current, err
			}
			changed = true
		}
		if changed {
			raw, err := json.Marshal(next)
			if err != nil {
				return current, err
			}
			if err = q.UpdateChannelPolicy(ctx, postgresdb.UpdateChannelPolicyParams{TenantID: request.TenantID, ChannelID: request.ChannelID, ProcessingPolicy: raw}); err != nil {
				return current, err
			}
		}
		return readChannelPolicy(ctx, q, request.TenantID, request.ChannelID)
	})
}

func jsonEqual(a, b any) bool {
	normalize := func(v any) ([]byte, error) {
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		return json.Marshal(value)
	}
	left, leftErr := normalize(a)
	right, rightErr := normalize(b)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}
