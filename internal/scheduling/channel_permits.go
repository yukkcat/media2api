package scheduling

// ChannelPermits owns the execution capacity gate. Every model, alias and
// caller routed to a channel shares that gate, including while the channel's
// credential is rotated. Zero disables the limit, never the occupancy count.
// Model counters are observation-only and cannot reject work.
func ChannelPermits(channelID, publicModelID, upstreamModelID string, limit int) []RemotePermit {
	return []RemotePermit{
		{Scope: PermitScopeChannel, ScopeID: channelID, Limit: limit},
		{Scope: PermitScopePublicModel, ScopeID: publicModelID},
		{Scope: PermitScopeChannelModel, ScopeID: ChannelModelScopeID(channelID, upstreamModelID)},
	}
}
