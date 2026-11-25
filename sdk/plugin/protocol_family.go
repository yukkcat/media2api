package plugin

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ProtocolFamilyCategory is display metadata, not a trust or execution policy.
type ProtocolFamilyCategory string

const (
	ProtocolFamilyOfficial ProtocolFamilyCategory = "official"
	ProtocolFamilyPlatform ProtocolFamilyCategory = "platform"
	ProtocolFamilyCustom   ProtocolFamilyCategory = "custom"
)

// ProtocolFamily explicitly relates independently versioned Client and Provider
// plugins for display. Hosts must scope grouping by registration origin; this
// identity never substitutes for the exact PluginKey or a Provider binding.
type ProtocolFamily struct {
	ID       string                 `json:"id"`
	Name     string                 `json:"name"`
	Category ProtocolFamilyCategory `json:"category"`
	Author   string                 `json:"author"`
}

var protocolFamilyIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$`)

func (family ProtocolFamily) Validate() error {
	if len(family.ID) > 256 || !protocolFamilyIDPattern.MatchString(family.ID) {
		return fmt.Errorf("protocol family ID must be a namespaced lowercase identifier of at most 256 bytes")
	}
	for _, field := range []struct{ name, value string }{{"name", family.Name}, {"author", family.Author}} {
		if field.value == "" || len(field.value) > 256 || strings.TrimSpace(field.value) != field.value ||
			!utf8.ValidString(field.value) || strings.IndexFunc(field.value, unicode.IsControl) != -1 {
			return fmt.Errorf("protocol family %s must contain 1 to 256 trimmed UTF-8 bytes without control characters", field.name)
		}
	}
	switch family.Category {
	case ProtocolFamilyOfficial, ProtocolFamilyPlatform, ProtocolFamilyCustom:
		return nil
	default:
		return fmt.Errorf("invalid protocol family category %q", family.Category)
	}
}
