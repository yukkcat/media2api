package intake

import "context"

type targetChannelContextKey struct{}

// WithTargetChannel freezes an HTTP routing constraint without granting any
// new access. Model authorization and active route checks remain mandatory.
func WithTargetChannel(ctx context.Context, channelID string) context.Context {
	return context.WithValue(ctx, targetChannelContextKey{}, channelID)
}
