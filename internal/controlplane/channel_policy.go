package controlplane

import (
	"context"
	"fmt"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

type ChannelPolicy struct {
	Version       int64                `json:"version"`
	Policy        channelpolicy.Policy `json:"policy"`
	ImageRules    ChannelImageRules    `json:"image_rules"`
	ResponseRules ChannelResponseRules `json:"response_rules"`
}

// Each editor submits its section and related rules as one transaction.
type ChannelPolicyUpdate struct {
	TenantID, ChannelID          string
	ExpectedVersion              int64                   `json:"expected_version"`
	Media                        *channelpolicy.Media    `json:"media,omitempty"`
	Request                      *channelpolicy.Request  `json:"request,omitempty"`
	Errors                       *channelpolicy.Errors   `json:"errors,omitempty"`
	ImageRules                   *[]media.ImageRule      `json:"image_rules,omitempty"`
	ExpectedImageRulesVersion    *int64                  `json:"expected_image_rules_version,omitempty"`
	ResponseRules                *provider.ResponseRules `json:"response_rules,omitempty"`
	ExpectedResponseRulesVersion *int64                  `json:"expected_response_rules_version,omitempty"`
}

type ChannelPolicyStore interface {
	GetChannelPolicy(context.Context, string, string) (ChannelPolicy, error)
	SaveChannelPolicy(context.Context, ChannelPolicyUpdate) (ChannelPolicy, error)
}

func (manager *ProviderConfigManager) GetChannelPolicy(ctx context.Context, tenant, channel string) (ChannelPolicy, error) {
	tenant, channel, err := normalizeProviderStatusIDs(tenant, channel)
	if err != nil {
		return ChannelPolicy{}, err
	}
	s, ok := manager.store.(ChannelPolicyStore)
	if !ok {
		return ChannelPolicy{}, ErrProviderConfigUnavailable
	}
	return s.GetChannelPolicy(ctx, tenant, channel)
}

func (r ChannelPolicyUpdate) Validate() error {
	if r.ExpectedVersion < 1 {
		return fmt.Errorf("invalid policy version")
	}
	if r.Media == nil && r.Request == nil && r.Errors == nil && r.ImageRules == nil && r.ResponseRules == nil {
		return fmt.Errorf("select a policy section to update")
	}
	if r.Media != nil {
		if err := r.Media.Validate(); err != nil {
			return err
		}
		if r.Media.StorageProfileID != "" && (r.Media.Storage != "S3" || r.Media.StorageProfileID == EnvironmentStorageProfileID) {
			return fmt.Errorf("a named storage profile requires cloud storage")
		}
	}
	if r.Request != nil {
		if err := r.Request.Validate(); err != nil {
			return err
		}
	}
	if r.Errors != nil {
		if err := r.Errors.Validate(); err != nil {
			return err
		}
	}
	if (r.ImageRules == nil) != (r.ExpectedImageRulesVersion == nil) {
		return fmt.Errorf("image rules and their version are required together")
	}
	if r.ImageRules != nil {
		if *r.ExpectedImageRulesVersion < 0 {
			return fmt.Errorf("invalid image rule version")
		}
		if err := media.ValidateImageRules(*r.ImageRules); err != nil {
			return err
		}
	}
	if (r.ResponseRules == nil) != (r.ExpectedResponseRulesVersion == nil) {
		return fmt.Errorf("response rules and their version are required together")
	}
	if r.ResponseRules != nil {
		if *r.ExpectedResponseRulesVersion < 1 {
			return fmt.Errorf("invalid response rule version")
		}
		if err := r.ResponseRules.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (manager *ProviderConfigManager) SaveChannelPolicy(ctx context.Context, r ChannelPolicyUpdate) (ChannelPolicy, error) {
	var err error
	r.TenantID, r.ChannelID, err = normalizeProviderStatusIDs(r.TenantID, r.ChannelID)
	if err != nil {
		return ChannelPolicy{}, err
	}
	if err = r.Validate(); err != nil {
		return ChannelPolicy{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	s, ok := manager.store.(ChannelPolicyStore)
	if !ok {
		return ChannelPolicy{}, ErrProviderConfigUnavailable
	}
	return s.SaveChannelPolicy(ctx, r)
}
