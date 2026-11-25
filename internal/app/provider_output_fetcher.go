package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/execution"
)

// providerOutputFetcher adapts the bounded remote media fetcher used for input
// preparation to provider outputs when a delivery requires image bytes.
type providerOutputFetcher struct {
	fetcher *artifactfetch.Fetcher
}

func (fetcher providerOutputFetcher) Open(ctx context.Context, _ execution.Plan, rawURL string) (io.ReadCloser, error) {
	if fetcher.fetcher == nil {
		return nil, errors.New("provider output fetcher is not configured")
	}
	result, err := fetcher.fetcher.Open(ctx, rawURL)
	if err != nil {
		return nil, fmt.Errorf("fetch provider output URL: %w", err)
	}
	if result.Body == nil {
		return nil, errors.New("provider output fetch returned an empty body")
	}
	return result.Body, nil
}

var _ artifactapp.RemoteFetcher = providerOutputFetcher{}
