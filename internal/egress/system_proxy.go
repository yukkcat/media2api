package egress

import (
	"context"
	"net/url"
)

type SystemProxyResolver func(context.Context, *url.URL) (*url.URL, error)

func defaultSystemProxyResolver(ctx context.Context, target *url.URL) (*url.URL, error) {
	return systemProxyFor(ctx, target)
}
