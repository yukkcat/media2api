package intake

import (
	"fmt"
	"regexp"
)

const ClientProtocolCustom = "CUSTOM_CLIENT"

var (
	clientProtocolPattern         = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	clientAdapterRevisionPattern  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~/-]{0,127}$`)
	clientTemplateRevisionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)
)

// ClientProtocolIdentity freezes the caller-facing contract used to create
// and later render one Job. TemplateRevision is present only for the bounded
// custom Client Protocol.
type ClientProtocolIdentity struct {
	Protocol         string
	AdapterRevision  string
	TemplateRevision string
}

func (identity ClientProtocolIdentity) Validate() error {
	if !clientProtocolPattern.MatchString(identity.Protocol) {
		return fmt.Errorf("Client Protocol must contain 1-64 uppercase letters, digits, or underscores")
	}
	if !clientAdapterRevisionPattern.MatchString(identity.AdapterRevision) {
		return fmt.Errorf("Client Protocol Adapter revision is invalid")
	}
	if identity.TemplateRevision != "" && !clientTemplateRevisionPattern.MatchString(identity.TemplateRevision) {
		return fmt.Errorf("Client Protocol Template revision is invalid")
	}
	if identity.Protocol == ClientProtocolCustom && identity.TemplateRevision == "" {
		return fmt.Errorf("custom Client Protocol requires a Template revision")
	}
	if identity.Protocol != ClientProtocolCustom && identity.TemplateRevision != "" {
		return fmt.Errorf("only the custom Client Protocol may use a Template revision")
	}
	return nil
}
