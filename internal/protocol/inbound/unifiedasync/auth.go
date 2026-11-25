package unifiedasyncin

import (
	"context"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

var ErrInvalidClientKey = clienthttp.ErrInvalidClientKey

type Authenticator = clienthttp.Authenticator
type AuthenticatorFunc = clienthttp.AuthenticatorFunc

func principalFromContext(ctx context.Context) (intake.AuthenticatedClient, bool) {
	return clienthttp.Principal(ctx)
}
