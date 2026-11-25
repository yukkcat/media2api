package platformimage

import (
	"github.com/yukkcat/media2api/internal/provider/openai"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

// ProtocolDocumentation describes downstream ingestion. The matching provider
// supplies separate documentation for its upstream address and credentials.
func ProtocolDocumentation() *publicplugin.Documentation {
	return openai.Media2APIProtocolDocumentation()
}
