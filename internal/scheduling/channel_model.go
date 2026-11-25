package scheduling

import (
	"crypto/sha256"

	"github.com/oklog/ulid/v2"
)

// ChannelModelScopeID is independent of public aliases and configuration
// revisions. Attempts keep the original channel/model pair through completion.
func ChannelModelScopeID(channelID, upstreamModel string) string {
	digest := sha256.Sum256([]byte(channelID + "\x00" + upstreamModel))
	var id ulid.ULID
	copy(id[:], digest[:16])
	return id.String()
}
