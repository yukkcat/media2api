package intake

import (
	"fmt"
	"slices"
	"strings"
)

// Empty mode is the historical ALL policy. SELECTED always requires at least
// one explicit protocol; an empty list never silently grants all formats.
func NormalizeProtocolPolicy(mode string, protocols []string) (string, []string, error) {
	if mode == "" {
		mode = "ALL"
	}
	if mode == "ALL" {
		if len(protocols) != 0 {
			return "", nil, fmt.Errorf("ALL mode cannot contain selected protocols")
		}
		return mode, []string{}, nil
	}
	if mode != "SELECTED" || len(protocols) == 0 || len(protocols) > 64 {
		return "", nil, fmt.Errorf("SELECTED mode requires 1–64 allowed protocols")
	}
	values := slices.Clone(protocols)
	for _, protocol := range values {
		if !ValidProtocolPermission(protocol) {
			return "", nil, fmt.Errorf("invalid allowed client protocol")
		}
	}
	slices.Sort(values)
	values = slices.Compact(values)
	return mode, values, nil
}

// Custom definitions share a runtime adapter, but never share a Key grant.
// Pin permission to the immutable template revision used by this request.
func (identity ClientProtocolIdentity) PermissionID() string {
	if identity.Protocol == ClientProtocolCustom {
		return ClientProtocolCustom + ":" + identity.TemplateRevision
	}
	return identity.Protocol
}

func ValidProtocolPermission(value string) bool {
	if revision, custom := strings.CutPrefix(value, ClientProtocolCustom+":"); custom {
		return clientTemplateRevisionPattern.MatchString(revision)
	}
	return value != ClientProtocolCustom && clientProtocolPattern.MatchString(value)
}

func (c AuthenticatedClient) ProtocolIdentityAllowed(identity ClientProtocolIdentity) bool {
	return identity.Validate() == nil && c.ProtocolAllowed(identity.PermissionID())
}

func (c AuthenticatedClient) ProtocolAllowed(protocol string) bool {
	mode, allowed, err := NormalizeProtocolPolicy(c.ProtocolMode, c.AllowedProtocols)
	return err == nil && (mode == "ALL" || slices.Contains(allowed, protocol))
}
