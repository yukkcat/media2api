//go:build !darwin

package egress

import (
	"context"
	"net/url"
)

func systemProxyFor(context.Context, *url.URL) (*url.URL, error) {
	return nil, nil
}
