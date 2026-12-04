package channelpolicy

import "strings"

const (
	SaveOnDemand            = "ON_DEMAND"
	SaveManaged             = "MANAGED"
	MaxOutputRetentionHours = 87600
)

func ValidOutputSaveMode(mode string) bool {
	return mode == SaveOnDemand || mode == SaveManaged
}

// ResolveMedia freezes platform defaults, channel overrides and caller intent.
// The request remains unchanged, so changing server defaults cannot change its
// idempotency fingerprint. Delivery is stored as a concrete forced policy.
func ResolveMedia(defaults, channel Media, requestedDelivery, fallbackDelivery, requestedMIME string) Media {
	result := defaults
	choose := func(override, fallback string) string {
		if override == "" || override == "INHERIT" {
			return fallback
		}
		return override
	}
	// Only new route planning resolves this policy. Existing Attempts read their
	// immutable snapshot directly and keep their original transport behavior.
	// New Attempts always follow the target protocol; obsolete system/channel
	// overrides must not survive as hidden execution settings.
	result.ReferenceTransport = "AUTO"
	result.ReferenceConversion = nil
	result.ReferenceFormat = ""
	result.CountMode = choose(channel.CountMode, defaults.CountMode)
	if result.CountMode == "" || result.CountMode == "INHERIT" {
		result.CountMode = "NATIVE"
	}
	result.LocalCountLimit = defaults.LocalCountLimit
	if channel.LocalCountLimit > 0 {
		result.LocalCountLimit = channel.LocalCountLimit
	}
	result.LocalCountOverflowMode = choose(channel.LocalCountOverflowMode, defaults.LocalCountOverflowMode)
	if result.LocalCountOverflowMode == "INHERIT" {
		result.LocalCountOverflowMode = ""
	}
	result.DefaultCount = defaults.DefaultCount
	if channel.DefaultImageCount > 0 {
		result.DefaultCount = channel.DefaultImageCount
	}
	result.MaxCount = defaults.MaxCount
	if channel.MaxImageCount > 0 {
		result.MaxCount = channel.MaxImageCount
	}
	if result.DefaultCount < 1 {
		result.DefaultCount = 1
	}
	if result.MaxCount < result.DefaultCount {
		result.DefaultCount = result.MaxCount
	}
	result.DefaultImageCount = 0
	result.MaxImageCount = 0
	result.OutputFormatMode = choose(channel.OutputFormatMode, defaults.OutputFormatMode)
	if result.OutputFormatMode == "" || result.OutputFormatMode == "INHERIT" {
		result.OutputFormatMode = "NATIVE"
	}
	result.ResponseFormatMode = choose(channel.ResponseFormatMode, defaults.ResponseFormatMode)
	if result.ResponseFormatMode == "" || result.ResponseFormatMode == "INHERIT" {
		result.ResponseFormatMode = "NATIVE"
	}
	if result.ArtifactURLTTLSeconds < 1 {
		result.ArtifactURLTTLSeconds = 15 * 60
	}
	result.Storage = choose(channel.Storage, defaults.Storage)
	result.OutputSaveMode = choose(channel.OutputSaveMode, choose(defaults.OutputSaveMode, SaveOnDemand))
	if channel.Storage == "S3" && channel.StorageProfileID != "" {
		result.StorageProfileID = channel.StorageProfileID
	}
	hours := 0
	if defaults.OutputRetentionHours != nil {
		hours = *defaults.OutputRetentionHours
	}
	if channel.OutputRetentionHours != nil {
		hours = *channel.OutputRetentionHours
	}
	result.OutputRetentionHours = &hours
	if result.Storage == "" || result.Storage == "INHERIT" {
		result.Storage = "LOCAL"
	}
	if result.Storage == "LOCAL" {
		result.StorageProfileID = ""
	}
	if result.UploadTimeoutSeconds == 0 {
		result.UploadTimeoutSeconds = 30
	}
	policy := "REQUEST"
	systemResponseMode := defaults.ResponseFormatMode
	if systemResponseMode == "" || systemResponseMode == "INHERIT" {
		systemResponseMode = "NATIVE"
	}
	channelResponseMode := channel.ResponseFormatMode
	switch channelResponseMode {
	case "", "INHERIT":
		if systemResponseMode == "LOCAL" {
			policy = choose(channel.Delivery, defaults.Delivery)
		}
	case "LOCAL":
		fallback := "REQUEST"
		if systemResponseMode == "LOCAL" {
			fallback = defaults.Delivery
		}
		policy = choose(channel.Delivery, fallback)
	}
	delivery := strings.ToUpper(fallbackDelivery)
	switch policy {
	case "DEFAULT_URL", "FORCE_URL":
		delivery = "URL"
	case "DEFAULT_BASE64", "FORCE_BASE64":
		delivery = "BASE64"
	}
	result.DeliveryForced = policy == "FORCE_URL" || policy == "FORCE_BASE64"
	if !result.DeliveryForced && requestedDelivery != "" {
		delivery = strings.ToUpper(requestedDelivery)
	}
	if delivery == "BASE64" {
		result.Delivery = "FORCE_BASE64"
	} else {
		result.Delivery = "FORCE_URL"
	}
	format := "NONE"
	if defaults.OutputFormatMode == "LOCAL" {
		format = defaults.OutputFormat
	}
	requestFormat := "NONE"
	if requestedMIME != "" {
		switch requestedMIME {
		case "image/png":
			requestFormat = "PNG"
		case "image/jpeg":
			requestFormat = "JPEG"
		case "image/webp":
			requestFormat = "WEBP"
		}
		format = requestFormat
	}
	result.OutputFormat = choose(channel.OutputFormat, format)
	if result.OutputFormatMode == "NATIVE" {
		result.OutputFormat = "NONE"
	}
	if result.OutputFormat == "REQUEST" {
		result.OutputFormat = requestFormat
	}
	if result.OutputFormat == "" || result.OutputFormat == "INHERIT" {
		result.OutputFormat = "NONE"
	}
	return result
}

// EffectiveCount applies local count policy. Native mode is a true pass-through:
// the provider owns defaults, validation and output limits.
func EffectiveCount(requested, defaultCount, maxCount int, policy Media) int {
	if policy.CountMode != "LOCAL" {
		return requested
	}
	if defaultCount < 1 {
		defaultCount = 1
	}
	if requested < 1 {
		requested = defaultCount
	}
	if maxCount < defaultCount || maxCount > 100 {
		maxCount = 100
	}
	if requested > maxCount {
		requested = maxCount
	}
	if policy.CountMode == "LOCAL" && policy.LocalCountLimit > 0 && requested > policy.LocalCountLimit {
		requested = policy.LocalCountLimit
	}
	return requested
}

func (m Media) OutputMIME() string {
	switch m.OutputFormat {
	case "PNG":
		return "image/png"
	case "JPEG":
		return "image/jpeg"
	case "WEBP":
		return "image/webp"
	default:
		return ""
	}
}

// OutputStorage returns the selected store for a concrete save mode.
func (m Media) OutputStorage() string {
	if !ValidOutputSaveMode(m.OutputSaveMode) {
		return ""
	}
	return m.Storage
}

func (m Media) Clone() Media { return Policy{Media: m}.Clone().Media }
