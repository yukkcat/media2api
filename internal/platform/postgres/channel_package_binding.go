package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/yukkcat/media2api/internal/controlplane"
)

type channelPackageValidator interface {
	ValidatePackageBinding(controlplane.ProtocolPluginInput, string, string) error
}

// The package row shares the transaction's lock with retirement. The executor
// binding remains separate so old Attempts keep resolving their frozen adapter.
func validateChannelPackageBinding(ctx context.Context, tx pgx.Tx, id, version, protocol, adapter, revision string, validator channelPackageValidator) error {
	if id == "" && version == "" {
		return nil
	}
	if err := controlplane.ValidateProtocolPluginIdentity(id, version); err != nil {
		return err
	}
	stored, err := scanProtocolPlugin(tx.QueryRow(ctx, protocolPluginSelect+` WHERE p.id=$1 AND v.version=$2 FOR SHARE OF p,v`, id, version))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && stored.Status != "PUBLISHED" {
		return fmt.Errorf("%w: select an exact published protocol package version", controlplane.ErrInvalidArgument)
	}
	if err != nil {
		return err
	}
	input := controlplane.ProtocolPluginInput{
		ID: stored.ID, Name: stored.Name, Author: stored.Author, Version: stored.Version, Description: stored.Description,
		Documentation: stored.Documentation, ClientDocumentation: stored.ClientDocumentation, ProviderDocumentation: stored.ProviderDocumentation,
		ClientDefinition: stored.ClientDefinition, ProviderDefinition: stored.ProviderDefinition,
	}
	validated, err := controlplane.ValidateProtocolPlugin(input)
	if err != nil {
		return err
	}
	if validated.RuntimeRevision != stored.RuntimeRevision {
		return fmt.Errorf("%w: protocol package revision is inconsistent", controlplane.ErrInvalidArgument)
	}
	if validated.CodeBacked {
		if revision != "" {
			return fmt.Errorf("%w: code protocol package cannot use a JSON template revision", controlplane.ErrInvalidArgument)
		}
		return validator.ValidatePackageBinding(input, protocol, adapter)
	}
	if protocol != "CUSTOM" || adapter != "custom-json/v1" || revision != stored.RuntimeRevision {
		return fmt.Errorf("%w: channel binding does not match the selected protocol package", controlplane.ErrInvalidArgument)
	}
	return nil
}
