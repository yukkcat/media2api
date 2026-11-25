package postgres

import (
	"context"
	"crypto/hmac"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/intake"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

type ClientKeyAuthenticator struct {
	queries *postgresdb.Queries
	pepper  []byte
}

func NewClientKeyAuthenticator(pool *pgxpool.Pool, pepper []byte) (*ClientKeyAuthenticator, error) {
	if pool == nil {
		return nil, fmt.Errorf("PostgreSQL pool is required")
	}
	if _, err := clientkey.Hash(pepper, "configuration-check"); err != nil {
		return nil, err
	}
	return &ClientKeyAuthenticator{
		queries: postgresdb.New(pool),
		pepper:  append([]byte(nil), pepper...),
	}, nil
}

func (a *ClientKeyAuthenticator) Authenticate(ctx context.Context, token string) (intake.AuthenticatedClient, error) {
	keyPrefix, err := clientkey.LookupPrefix(token)
	if err != nil {
		return intake.AuthenticatedClient{}, clientkey.ErrInvalid
	}
	presentedHash, err := clientkey.Hash(a.pepper, token)
	if err != nil {
		return intake.AuthenticatedClient{}, err
	}
	row, err := a.queries.FindActiveClientKeyByPrefix(ctx, postgresdb.FindActiveClientKeyByPrefixParams{KeyPrefix: keyPrefix})
	if errors.Is(err, pgx.ErrNoRows) {
		return intake.AuthenticatedClient{}, clientkey.ErrInvalid
	}
	if err != nil {
		return intake.AuthenticatedClient{}, translateDatabaseError("authenticate Client Key", err)
	}
	if !hmac.Equal(row.SecretHash, presentedHash[:]) {
		return intake.AuthenticatedClient{}, clientkey.ErrInvalid
	}
	tenantID, err := publicID(row.TenantID, idPrefixTenant)
	if err != nil {
		return intake.AuthenticatedClient{}, err
	}
	clientKeyID, err := publicID(row.ID, idPrefixClientKey)
	if err != nil {
		return intake.AuthenticatedClient{}, err
	}
	client := intake.AuthenticatedClient{
		TenantID:    tenantID,
		ClientKeyID: clientKeyID,

		ProtocolMode: row.ProtocolMode, AllowedProtocols: append([]string{}, row.AllowedProtocols...),
	}
	if err := client.Validate(); err != nil {
		return intake.AuthenticatedClient{}, fmt.Errorf("stored Client Key policy is invalid: %w", err)
	}
	return client, nil
}

var _ clientkey.Authenticator = (*ClientKeyAuthenticator)(nil)
