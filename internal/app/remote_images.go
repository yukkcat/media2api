package app

import "github.com/yukkcat/media2api/internal/artifactfetch"

// newRemoteImageReader is the composition root for remote image acquisition.
// Inputs, managed provider outputs, projections and previews share MIME, URL,
// egress and transport policy; only their byte budgets differ. Protocol and
// provider adapters describe sources and never construct their own downloaders.
func (a *Application) newRemoteImageReader(maxBytes int64) (artifactfetch.Reader, error) {
	return artifactfetch.New(artifactfetch.FetchPolicy{
		MaxBytes:             maxBytes,
		Egress:               a.outboundEgress(),
		AllowUnspecifiedMIME: true,
	})
}
