package postgres

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/yukkcat/media2api/internal/controlplane"
)

func TestTranslateRouteConfigWriteErrorPreservesTypedParentFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want error
	}{
		{
			name: "channel foreign key",
			err: &pgconn.PgError{
				ConstraintName: "model_revision_routes_v2_channel_fk",
				Message:        "insert or update on table violates foreign key constraint",
			},
			want: controlplane.ErrChannelNotFound,
		},
		{
			name: "trigger missing channel",
			err: &pgconn.PgError{
				Message: "model revision route references a missing Channel",
			},
			want: controlplane.ErrChannelNotFound,
		},
		{
			name: "revision foreign key",
			err: &pgconn.PgError{
				ConstraintName: "model_revision_routes_v2_revision_fk",
			},
			want: controlplane.ErrModelRevisionNotFound,
		},
		{
			name: "duplicate route",
			err: &pgconn.PgError{
				ConstraintName: "model_revision_routes_v2_pkey",
			},
			want: controlplane.ErrRouteConflict,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := translateRouteConfigWriteError(test.err, "insert Route Candidate")
			if !errors.Is(got, test.want) {
				t.Fatalf("translated error = %v, want errors.Is(..., %v)", got, test.want)
			}
		})
	}
}

func TestTranslateRouteConfigWriteErrorMapsTemplateValidationToInvalidArgument(t *testing.T) {
	t.Parallel()

	err := &pgconn.PgError{Message: "custom protocol routes require a Protocol Template revision"}
	got := translateRouteConfigWriteError(err, "insert Route Candidate")
	if !errors.Is(got, controlplane.ErrInvalidArgument) {
		t.Fatalf("translated error = %v, want ErrInvalidArgument", got)
	}
}

func TestSingleActiveChannelKeyConstraintMapsToConflict(t *testing.T) {
	err := &pgconn.PgError{Code: "23505", ConstraintName: "provider_credentials_one_active_per_channel"}
	if got := translateProviderConfigWriteError(err, "create channel Key"); !errors.Is(got, controlplane.ErrCredentialConflict) {
		t.Fatalf("database conflict = %v", got)
	}
}
