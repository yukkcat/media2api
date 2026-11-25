package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/controlplane"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func TestGetChannelsRejectsInvalidRuntimeRead(t *testing.T) {
	t.Parallel()
	tenantID, channelID := ulid.Make().String(), ulid.Make().String()
	tooMany := make([]string, 101)
	for index := range tooMany {
		tooMany[index] = ulid.Make().String()
	}
	tests := []struct {
		name       string
		tenantID   string
		channelIDs []string
	}{
		{"missing tenant", "", []string{channelID}},
		{"public tenant ID", "ten_" + tenantID, []string{channelID}},
		{"lowercase tenant", strings.ToLower(tenantID), []string{channelID}},
		{"empty batch", tenantID, nil},
		{"too many IDs", tenantID, tooMany},
		{"public channel ID", tenantID, []string{"chn_" + channelID}},
		{"lowercase channel", tenantID, []string{strings.ToLower(channelID)}},
		{"invalid channel", tenantID, []string{"invalid"}},
		{"duplicate channels", tenantID, []string{channelID, channelID}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			repository := &OperatorRepository{queries: postgresdb.New(nil)}
			channels, err := repository.GetChannels(context.Background(), test.tenantID, test.channelIDs)
			if !errors.Is(err, controlplane.ErrInvalidArgument) || channels != nil {
				t.Fatalf("GetChannels() = %v, %v; want nil, ErrInvalidArgument", channels, err)
			}
		})
	}
}

func TestGetChannelsRequiresConfiguredRepository(t *testing.T) {
	t.Parallel()
	for _, repository := range []*OperatorRepository{nil, {}} {
		channels, err := repository.GetChannels(context.Background(), ulid.Make().String(), []string{ulid.Make().String()})
		if channels != nil || !errors.Is(err, controlplane.ErrProviderConfigUnavailable) {
			t.Fatalf("GetChannels() = %v, %v; want nil, ErrProviderConfigUnavailable", channels, err)
		}
	}
}
