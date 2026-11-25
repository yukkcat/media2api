package platformimage

import (
	"fmt"
	"strings"

	"github.com/yukkcat/media2api/internal/intake"
)

// ParseDeliveryPolicy converts the persisted system-settings spelling into the
// protocol handler spelling. Keeping this conversion here prevents database
// enum names from leaking into the image adapter.
func ParseDeliveryPolicy(value string) (DeliveryPolicy, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "REQUEST":
		return DeliveryPolicyRequest, nil
	case "DEFAULT_URL":
		return DeliveryPolicyDefaultURL, nil
	case "DEFAULT_BASE64":
		return DeliveryPolicyDefaultB64, nil
	case "FORCE_URL":
		return DeliveryPolicyForceURL, nil
	case "FORCE_BASE64":
		return DeliveryPolicyForceB64, nil
	default:
		return "", fmt.Errorf("invalid persisted delivery policy %q", value)
	}
}

// ParseOutputFormat converts the persisted system-settings value into the
// lowercase media contract spelling. NONE is intentionally represented by an
// empty string so no provider-specific output constraint is added.
func ParseOutputFormat(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "NONE":
		return "", nil
	case "PNG":
		return "png", nil
	case "JPEG", "JPG":
		return "jpeg", nil
	case "WEBP":
		return "webp", nil
	default:
		return "", fmt.Errorf("invalid persisted output format %q", value)
	}
}

// DeliveryPolicy controls the response representation of the platform image
// protocol. It belongs to the caller-facing protocol configuration; Providers
// never decide whether a completed Artifact is rendered as a URL or Base64.
type DeliveryPolicy string

const (
	DeliveryPolicyRequest    DeliveryPolicy = "request"
	DeliveryPolicyDefaultURL DeliveryPolicy = "default_url"
	DeliveryPolicyDefaultB64 DeliveryPolicy = "default_base64"
	DeliveryPolicyForceURL   DeliveryPolicy = "force_url"
	DeliveryPolicyForceB64   DeliveryPolicy = "force_base64"
)

func (p DeliveryPolicy) Valid() bool {
	switch p {
	case DeliveryPolicyRequest, DeliveryPolicyDefaultURL, DeliveryPolicyDefaultB64,
		DeliveryPolicyForceURL, DeliveryPolicyForceB64:
		return true
	default:
		return false
	}
}

// ResolveDelivery applies the platform protocol's explicit precedence:
// forced policy, request value, configured default, then URL. A forced policy
// deliberately wins over a conflicting request; delivery policy is a server
// contract, so callers always receive the representation selected by it.
func ResolveDelivery(policy DeliveryPolicy, requested string) (intake.Delivery, error) {
	if policy == "" {
		policy = DeliveryPolicyRequest
	}
	if !policy.Valid() {
		return "", fmt.Errorf("invalid delivery policy %q", policy)
	}
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested == "base64" {
		requested = "b64_json"
	}
	if requested != "" && requested != "url" && requested != "b64_json" {
		return "", fmt.Errorf("response_format must be url or b64_json")
	}
	forced := intake.Delivery("")
	defaultDelivery := intake.DeliveryURL
	switch policy {
	case DeliveryPolicyDefaultB64, DeliveryPolicyForceB64:
		defaultDelivery = intake.DeliveryBase64
	}
	switch policy {
	case DeliveryPolicyForceURL:
		forced = intake.DeliveryURL
	case DeliveryPolicyForceB64:
		forced = intake.DeliveryBase64
	}
	if forced != "" {
		return forced, nil
	}
	if requested == "url" {
		return intake.DeliveryURL, nil
	}
	if requested == "b64_json" {
		return intake.DeliveryBase64, nil
	}
	return defaultDelivery, nil
}
