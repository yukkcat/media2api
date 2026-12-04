package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/egress"
)

var (
	ErrSystemSettingsUnavailable = errors.New("system settings are temporarily unavailable")
	ErrSystemSettingsConflict    = errors.New("system settings have changed")
)

const (
	// StorageModeEnvironment is an internal sentinel for deployment defaults;
	// it is not accepted by the Operator settings API.
	StorageModeEnvironment      = "ENVIRONMENT"
	StorageModeLocal            = "LOCAL"
	StorageModeProfile          = "PROFILE"
	EnvironmentStorageProfileID = "environment"

	StorageProviderS3 = "S3"

	DeliveryPolicyRequest              = "REQUEST"
	DeliveryPolicyDefaultURL           = "DEFAULT_URL"
	DeliveryPolicyDefaultB64           = "DEFAULT_BASE64"
	DeliveryPolicyForceURL             = "FORCE_URL"
	DeliveryPolicyForceB64             = "FORCE_BASE64"
	OutputFormatNone                   = "NONE"
	OutputFormatPNG                    = "PNG"
	OutputFormatJPEG                   = "JPEG"
	OutputFormatWEBP                   = "WEBP"
	ParameterModeNative                = "NATIVE"
	ParameterModeLocal                 = "LOCAL"
	ImagesProtocolMedia2API            = "MEDIA2API"
	ImagesProtocolOpenAI               = "OPENAI"
	LocalCountOverflowTruncate         = "TRUNCATE"
	LocalCountOverflowKeepAll          = "KEEP_ALL"
	DefaultImageCount                  = 1
	DefaultMaxImageCount               = 100
	DefaultLocalCountLimit             = 10
	DefaultUpstreamTimeoutSeconds      = 300
	DefaultInputDownloadTimeoutSeconds = 120
	DefaultSyncWaitTimeoutSeconds      = 360
	RetryRouteOriginal                 = "ORIGINAL_CHANNEL_FIRST"
	RetryRouteOther                    = "OTHER_CHANNELS_FIRST"
	RetryRoutePriority                 = "PRIORITY_WEIGHT"
	DefaultRetryStatusCodes            = "100-199,300-399,401-407,409-499,500-503,505-523,525-599"
	DefaultRetryMaxRetries             = 2
	DefaultCooldownStatusCodes         = "401-407,423,429,500-503,505-523,525-599"
	DefaultCooldownSeconds             = 0
)

// StorageProfile is the redacted public configuration for one S3-compatible
// destination. Credentials are exposed only as configured flags.
type StorageProfile struct {
	ID                  string
	Name                string
	Provider            string
	Endpoint            string
	PublicEndpoint      string
	Bucket              string
	Region              string
	Secure              bool
	PathStyle           bool
	AccessKeyConfigured bool
	SecretKeyConfigured bool
	InUse               bool
}

// StorageProfileRuntime includes decrypted credentials for application wiring.
type StorageProfileRuntime struct {
	StorageProfile
	AccessKey string
	SecretKey string
}

// StorageProfileUpdate is a full configuration value with write-only
// credential patches. Omitted and blank credentials preserve the current value.
type StorageProfileUpdate struct {
	ID             string
	Name           string
	Provider       string
	Endpoint       string
	PublicEndpoint string
	Bucket         string
	Region         string
	Secure         bool
	PathStyle      bool
	AccessKey      *string
	SecretKey      *string
}

// SystemSettings is the public, redacted projection used by the Operator UI.
// Credentials are represented only by configured flags.
type SystemSettings struct {
	ConfigVersion               int64
	StorageMode                 string
	DefaultStorageProfileID     string
	StorageProfiles             []StorageProfile
	ImagesEndpointProtocol      string
	ResponseDeliveryPolicy      string
	DefaultOutputFormat         string
	ImageCountMode              string
	DefaultImageCount           int
	MaxImageCount               int
	LocalCountLimit             int
	LocalCountOverflowMode      string
	OutputFormatMode            string
	ResponseFormatMode          string
	UploadTimeoutSeconds        int
	UpstreamTimeoutSeconds      int
	InputDownloadTimeoutSeconds int
	SyncWaitTimeoutSeconds      int
	ArtifactURLTTLSeconds       int
	OutputSaveMode              string
	OutputRetentionHours        int
	LocalPublicEndpoint         string
	OutboundProxyConfigured     bool
	RetryEnabled                bool
	RetryStatusCodes            string
	RetryMaxRetries             int
	RetryRoutePreference        string
	CooldownEnabled             bool
	CooldownStatusCodes         string
	CooldownSeconds             int
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
}

// SystemSettingsRuntime contains the same settings plus credentials for
// internal application wiring. It never crosses the HTTP control-plane boundary.
type SystemSettingsRuntime struct {
	SystemSettings
	OutboundProxyURL       string
	StorageProfilesRuntime []StorageProfileRuntime
}

// ProxyURLForDisplay keeps the useful endpoint and port visible in the
// Operator UI while never exposing proxy credentials.
func ProxyURLForDisplay(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	value, err := url.Parse(raw)
	if err != nil || value.Scheme == "" || value.Host == "" {
		return ""
	}
	value.User = nil
	return value.String()
}

type SystemSettingsUpdate struct {
	ExpectedVersion             int64
	StorageMode                 string
	DefaultStorageProfileID     string
	StorageProfiles             *[]StorageProfileUpdate
	ImagesEndpointProtocol      string
	ResponseDeliveryPolicy      string
	DefaultOutputFormat         string
	ImageCountMode              string
	DefaultImageCount           int
	MaxImageCount               int
	LocalCountLimit             int
	LocalCountOverflowMode      string
	OutputFormatMode            string
	ResponseFormatMode          string
	UploadTimeoutSeconds        int
	UpstreamTimeoutSeconds      int
	InputDownloadTimeoutSeconds int
	SyncWaitTimeoutSeconds      int
	ArtifactURLTTLSeconds       int
	OutputSaveMode              string
	OutputRetentionHours        *int
	LocalPublicEndpoint         string
	OutboundProxyURL            *string
	RetryEnabled                bool
	RetryStatusCodes            string
	RetryMaxRetries             int
	RetryRoutePreference        string
	CooldownEnabled             bool
	CooldownStatusCodes         string
	CooldownSeconds             int
}

type SystemSettingsStore interface {
	GetSystemSettings(context.Context) (SystemSettingsRuntime, error)
	SaveSystemSettings(context.Context, SystemSettingsUpdate) (SystemSettingsRuntime, error)
}

type SystemSettingsManager struct {
	store SystemSettingsStore
}

func NewSystemSettingsManager(store SystemSettingsStore) (*SystemSettingsManager, error) {
	if store == nil {
		return nil, fmt.Errorf("System Settings Store is required")
	}
	return &SystemSettingsManager{store: store}, nil
}

// ResolveStorageMode selects the storage target for new Attempts, using
// deployment defaults only when no persisted mode is available.
func ResolveStorageMode(configuredMode, environmentDriver string) string {
	if configuredMode != "" && configuredMode != StorageModeEnvironment {
		return configuredMode
	}
	driver := strings.ToLower(strings.TrimSpace(environmentDriver))
	if driver != "" && driver != "local" {
		return StorageModeProfile
	}
	return StorageModeLocal
}

func (manager *SystemSettingsManager) GetSystemSettings(ctx context.Context) (SystemSettingsRuntime, error) {
	if manager == nil || manager.store == nil {
		return SystemSettingsRuntime{}, ErrSystemSettingsUnavailable
	}
	settings, err := manager.store.GetSystemSettings(ctx)
	if err != nil {
		return SystemSettingsRuntime{}, err
	}
	if !channelpolicy.ValidOutputSaveMode(settings.OutputSaveMode) {
		return SystemSettingsRuntime{}, fmt.Errorf("%w: invalid persisted output_save_mode", ErrSystemSettingsUnavailable)
	}
	return settings, nil
}

func (manager *SystemSettingsManager) SaveSystemSettings(ctx context.Context, request SystemSettingsUpdate) (SystemSettingsRuntime, error) {
	if manager == nil || manager.store == nil {
		return SystemSettingsRuntime{}, ErrSystemSettingsUnavailable
	}
	request = normalizeSystemSettingsUpdate(request)
	if err := validateSystemSettingsUpdate(request); err != nil {
		return SystemSettingsRuntime{}, err
	}
	if err := validateStorageProfiles(request); err != nil {
		return SystemSettingsRuntime{}, err
	}
	if request.StorageMode == StorageModeProfile && request.DefaultStorageProfileID == "" {
		return SystemSettingsRuntime{}, fmt.Errorf("%w: default_storage_profile_id is required when profile storage is selected", ErrInvalidArgument)
	}
	if request.StorageMode == StorageModeProfile {
		if err := manager.validateSelectedStorageCredentials(ctx, request); err != nil {
			return SystemSettingsRuntime{}, err
		}
	}
	return manager.store.SaveSystemSettings(ctx, request)
}

func (manager *SystemSettingsManager) validateSelectedStorageCredentials(ctx context.Context, request SystemSettingsUpdate) error {
	current, err := manager.store.GetSystemSettings(ctx)
	if err != nil {
		return fmt.Errorf("%w: cannot verify selected storage credentials: %w", ErrSystemSettingsUnavailable, err)
	}
	accessConfigured, secretConfigured := false, false
	if request.StorageProfiles == nil {
		accessConfigured = currentConfigured(current, request.DefaultStorageProfileID, true)
		secretConfigured = currentConfigured(current, request.DefaultStorageProfileID, false)
	} else {
		for _, profile := range *request.StorageProfiles {
			if profile.ID == request.DefaultStorageProfileID {
				accessConfigured = profile.AccessKey != nil || currentConfigured(current, profile.ID, true)
				secretConfigured = profile.SecretKey != nil || currentConfigured(current, profile.ID, false)
				break
			}
		}
	}
	if !accessConfigured || !secretConfigured {
		return fmt.Errorf("%w: selected storage profile requires both access and secret keys", ErrInvalidArgument)
	}
	return nil
}

func currentConfigured(current SystemSettingsRuntime, id string, access bool) bool {
	for _, profile := range current.StorageProfiles {
		if profile.ID != id {
			continue
		}
		if access {
			return profile.AccessKeyConfigured
		}
		return profile.SecretKeyConfigured
	}
	return false
}

func normalizeSystemSettingsUpdate(request SystemSettingsUpdate) SystemSettingsUpdate {
	request.StorageMode = strings.ToUpper(strings.TrimSpace(request.StorageMode))
	request.ImagesEndpointProtocol = strings.ToUpper(strings.TrimSpace(request.ImagesEndpointProtocol))
	if request.ImagesEndpointProtocol == "" {
		request.ImagesEndpointProtocol = ImagesProtocolMedia2API
	}
	request.ResponseDeliveryPolicy = strings.ToUpper(strings.TrimSpace(request.ResponseDeliveryPolicy))
	request.DefaultOutputFormat = strings.ToUpper(strings.TrimSpace(request.DefaultOutputFormat))
	request.ImageCountMode = strings.ToUpper(strings.TrimSpace(request.ImageCountMode))
	request.LocalCountOverflowMode = strings.ToUpper(strings.TrimSpace(request.LocalCountOverflowMode))
	if request.LocalCountOverflowMode == "" {
		request.LocalCountOverflowMode = LocalCountOverflowTruncate
	}
	request.OutputFormatMode = strings.ToUpper(strings.TrimSpace(request.OutputFormatMode))
	request.ResponseFormatMode = strings.ToUpper(strings.TrimSpace(request.ResponseFormatMode))
	if request.ImageCountMode == "" {
		request.ImageCountMode = ParameterModeNative
	}
	if request.OutputFormatMode == "" {
		request.OutputFormatMode = ParameterModeNative
	}
	if request.ResponseFormatMode == "" {
		request.ResponseFormatMode = ParameterModeNative
	}
	if request.DefaultImageCount == 0 {
		request.DefaultImageCount = DefaultImageCount
	}
	if request.MaxImageCount == 0 {
		request.MaxImageCount = DefaultMaxImageCount
	}
	if request.LocalCountLimit == 0 {
		request.LocalCountLimit = DefaultLocalCountLimit
	}
	if request.UpstreamTimeoutSeconds == 0 {
		request.UpstreamTimeoutSeconds = DefaultUpstreamTimeoutSeconds
	}
	if request.InputDownloadTimeoutSeconds == 0 {
		request.InputDownloadTimeoutSeconds = DefaultInputDownloadTimeoutSeconds
	}
	if request.SyncWaitTimeoutSeconds == 0 {
		request.SyncWaitTimeoutSeconds = DefaultSyncWaitTimeoutSeconds
	}
	request.LocalPublicEndpoint = strings.TrimRight(strings.TrimSpace(request.LocalPublicEndpoint), "/")
	if request.OutboundProxyURL != nil {
		value := strings.TrimSpace(*request.OutboundProxyURL)
		request.OutboundProxyURL = &value
	}
	request.DefaultStorageProfileID = strings.TrimSpace(request.DefaultStorageProfileID)
	if request.StorageProfiles != nil {
		for index := range *request.StorageProfiles {
			profile := &(*request.StorageProfiles)[index]
			profile.ID = strings.TrimSpace(profile.ID)
			profile.Name = strings.TrimSpace(profile.Name)
			profile.Provider = strings.ToUpper(strings.TrimSpace(profile.Provider))
			profile.Endpoint = strings.TrimSpace(profile.Endpoint)
			profile.PublicEndpoint = strings.TrimSpace(profile.PublicEndpoint)
			profile.Bucket = strings.TrimSpace(profile.Bucket)
			profile.Region = strings.TrimSpace(profile.Region)
			profile.AccessKey = normalizeStorageCredential(profile.AccessKey)
			profile.SecretKey = normalizeStorageCredential(profile.SecretKey)
		}
	}
	request.RetryStatusCodes = strings.TrimSpace(request.RetryStatusCodes)
	if request.RetryStatusCodes == "" {
		request.RetryStatusCodes = DefaultRetryStatusCodes
	}
	request.RetryRoutePreference = strings.ToUpper(strings.TrimSpace(request.RetryRoutePreference))
	if request.RetryRoutePreference == "" {
		request.RetryRoutePreference = RetryRouteOther
	}
	request.CooldownStatusCodes = strings.TrimSpace(request.CooldownStatusCodes)
	if request.CooldownStatusCodes == "" {
		request.CooldownStatusCodes = DefaultCooldownStatusCodes
	}
	return request
}

func normalizeStorageCredential(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func validateSystemSettingsUpdate(request SystemSettingsUpdate) error {
	if !channelpolicy.ValidOutputSaveMode(request.OutputSaveMode) {
		return fmt.Errorf("%w: invalid output_save_mode", ErrInvalidArgument)
	}
	if request.OutputRetentionHours != nil && (*request.OutputRetentionHours < 0 || *request.OutputRetentionHours > channelpolicy.MaxOutputRetentionHours) {
		return fmt.Errorf("%w: output_retention_hours must be between 0 and %d", ErrInvalidArgument, channelpolicy.MaxOutputRetentionHours)
	}
	if request.ExpectedVersion < 1 {
		return fmt.Errorf("%w: config_version must be positive", ErrInvalidArgument)
	}
	if request.StorageMode != StorageModeLocal && request.StorageMode != StorageModeProfile {
		return fmt.Errorf("%w: storage_mode is invalid", ErrInvalidArgument)
	}
	if request.ImagesEndpointProtocol != ImagesProtocolMedia2API && request.ImagesEndpointProtocol != ImagesProtocolOpenAI {
		return fmt.Errorf("%w: images_endpoint_protocol is invalid", ErrInvalidArgument)
	}
	if request.LocalCountOverflowMode != LocalCountOverflowTruncate && request.LocalCountOverflowMode != LocalCountOverflowKeepAll {
		return fmt.Errorf("%w: local_count_overflow_mode is invalid", ErrInvalidArgument)
	}
	switch request.ResponseDeliveryPolicy {
	case DeliveryPolicyRequest, DeliveryPolicyDefaultURL, DeliveryPolicyDefaultB64, DeliveryPolicyForceURL, DeliveryPolicyForceB64:
	default:
		return fmt.Errorf("%w: response_delivery_policy is invalid", ErrInvalidArgument)
	}
	switch request.DefaultOutputFormat {
	case OutputFormatNone, OutputFormatPNG, OutputFormatJPEG, OutputFormatWEBP:
	default:
		return fmt.Errorf("%w: default_output_format is invalid", ErrInvalidArgument)
	}
	for name, value := range map[string]string{
		"image_count_mode":     request.ImageCountMode,
		"output_format_mode":   request.OutputFormatMode,
		"response_format_mode": request.ResponseFormatMode,
	} {
		if value != ParameterModeNative && value != ParameterModeLocal {
			return fmt.Errorf("%w: %s is invalid", ErrInvalidArgument, name)
		}
	}
	if request.DefaultImageCount < 1 || request.DefaultImageCount > 100 {
		return fmt.Errorf("%w: default_image_count must be between 1 and 100", ErrInvalidArgument)
	}
	if request.MaxImageCount < request.DefaultImageCount || request.MaxImageCount > 100 {
		return fmt.Errorf("%w: max_image_count must be between default_image_count and 100", ErrInvalidArgument)
	}
	if request.LocalCountLimit < 1 || request.LocalCountLimit > 100 {
		return fmt.Errorf("%w: local_count_limit must be between 1 and 100", ErrInvalidArgument)
	}
	if request.RetryMaxRetries < 0 || request.RetryMaxRetries > 100 {
		return fmt.Errorf("%w: retry_max_retries must be between 0 and 100", ErrInvalidArgument)
	}
	if request.RetryRoutePreference != RetryRouteOriginal && request.RetryRoutePreference != RetryRouteOther && request.RetryRoutePreference != RetryRoutePriority {
		return fmt.Errorf("%w: retry_route_preference is invalid", ErrInvalidArgument)
	}
	if err := validateStatusCodeExpression(request.RetryStatusCodes, "retry_status_codes"); err != nil {
		return err
	}
	if request.CooldownSeconds < 0 || request.CooldownSeconds > 86400 {
		return fmt.Errorf("%w: cooldown_seconds must be between 0 and 86400", ErrInvalidArgument)
	}
	if err := validateStatusCodeExpression(request.CooldownStatusCodes, "cooldown_status_codes"); err != nil {
		return err
	}
	if request.UploadTimeoutSeconds < 1 || request.UploadTimeoutSeconds > 600 {
		return fmt.Errorf("%w: upload_timeout_seconds must be between 1 and 600", ErrInvalidArgument)
	}
	if request.UpstreamTimeoutSeconds < 5 || request.UpstreamTimeoutSeconds > 1800 {
		return fmt.Errorf("%w: upstream_timeout_seconds must be between 5 and 1800", ErrInvalidArgument)
	}
	if request.InputDownloadTimeoutSeconds < 5 || request.InputDownloadTimeoutSeconds > 600 {
		return fmt.Errorf("%w: input_download_timeout_seconds must be between 5 and 600", ErrInvalidArgument)
	}
	if request.SyncWaitTimeoutSeconds < 5 || request.SyncWaitTimeoutSeconds > 1800 {
		return fmt.Errorf("%w: sync_wait_timeout_seconds must be between 5 and 1800", ErrInvalidArgument)
	}
	if request.ArtifactURLTTLSeconds < 1 || request.ArtifactURLTTLSeconds > 604800 {
		return fmt.Errorf("%w: artifact_url_ttl_seconds must be between 1 and 604800", ErrInvalidArgument)
	}
	for label, value := range map[string]string{
		"local_public_endpoint": request.LocalPublicEndpoint,
		"outbound_proxy_url":    optionalString(request.OutboundProxyURL),
	} {
		if len(value) > 1024 {
			return fmt.Errorf("%w: %s is too long", ErrInvalidArgument, label)
		}
	}
	if request.OutboundProxyURL != nil && *request.OutboundProxyURL != "" {
		if _, err := egress.ParseProxyURL(*request.OutboundProxyURL); err != nil {
			return fmt.Errorf("%w: outbound_proxy_url must be an absolute HTTP(S) or SOCKS5 URL with a valid host and port", ErrInvalidArgument)
		}
	}
	if err := validateHTTPSEndpoint(request.LocalPublicEndpoint, "local_public_endpoint", true); err != nil {
		return err
	}
	return nil
}

func validateStorageProfiles(request SystemSettingsUpdate) error {
	if request.DefaultStorageProfileID == EnvironmentStorageProfileID {
		return fmt.Errorf("%w: the environment storage profile id is reserved", ErrInvalidArgument)
	}
	profiles := []StorageProfileUpdate(nil)
	if request.StorageProfiles != nil {
		profiles = *request.StorageProfiles
	}
	seen := make(map[string]struct{}, len(profiles))
	selectedFound := false
	for _, profile := range profiles {
		if profile.ID == EnvironmentStorageProfileID {
			return fmt.Errorf("%w: the environment storage profile id is reserved", ErrInvalidArgument)
		}
		if profile.ID != "" {
			if len(profile.ID) > 128 || !validStorageProfileID(profile.ID) {
				return fmt.Errorf("%w: storage profile id is invalid", ErrInvalidArgument)
			}
			if _, exists := seen[profile.ID]; exists {
				return fmt.Errorf("%w: duplicate storage profile id %q", ErrInvalidArgument, profile.ID)
			}
			seen[profile.ID] = struct{}{}
			if profile.ID == request.DefaultStorageProfileID {
				selectedFound = true
			}
		}
		if len(profile.Name) == 0 || len(profile.Name) > 120 {
			return fmt.Errorf("%w: storage profile name is required and must be at most 120 characters", ErrInvalidArgument)
		}
		if profile.Provider != StorageProviderS3 {
			return fmt.Errorf("%w: storage profile provider must be S3", ErrInvalidArgument)
		}
		for label, value := range map[string]string{
			"endpoint": profile.Endpoint, "public_endpoint": profile.PublicEndpoint,
			"bucket": profile.Bucket, "region": profile.Region,
		} {
			if len(value) > 1024 {
				return fmt.Errorf("%w: storage profile %s is too long", ErrInvalidArgument, label)
			}
		}
		if profile.Endpoint == "" || profile.Bucket == "" {
			return fmt.Errorf("%w: storage profile endpoint and bucket are required", ErrInvalidArgument)
		}
		if err := validateHTTPSEndpoint(profile.Endpoint, "storage_profile.endpoint", false); err != nil {
			return err
		}
		if err := validateHTTPSEndpoint(profile.PublicEndpoint, "storage_profile.public_endpoint", false); err != nil {
			return err
		}
	}
	// An omitted storage_profiles patch preserves the persisted profile list;
	// the selected ID is validated against that list and its credentials by the
	// manager before the update is written. When a list is supplied, require
	// the selected profile to be part of that complete replacement.
	if request.StorageMode == StorageModeProfile && request.StorageProfiles != nil && !selectedFound {
		return fmt.Errorf("%w: default_storage_profile_id must identify a submitted profile", ErrInvalidArgument)
	}
	return nil
}

func validStorageProfileID(value string) bool {
	for _, c := range value {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return value != ""
}

// ValidStorageProfileID validates a stable profile identifier supplied by the
// operator API or persisted in a processing policy snapshot.
func ValidStorageProfileID(value string) bool { return validStorageProfileID(value) }

func optionalString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func validateStatusCodeExpression(value, field string) error {
	if len(value) > 512 {
		return fmt.Errorf("%w: %s is too long", ErrInvalidArgument, field)
	}
	if strings.TrimSpace(value) == "" {
		return nil
	}
	for _, part := range strings.Split(value, ",") {
		bounds := strings.Split(strings.TrimSpace(part), "-")
		if len(bounds) > 2 || strings.TrimSpace(bounds[0]) == "" {
			return fmt.Errorf("%w: %s is invalid", ErrInvalidArgument, field)
		}
		start, err := strconv.Atoi(strings.TrimSpace(bounds[0]))
		if err != nil || start < 100 || start > 599 {
			return fmt.Errorf("%w: %s must contain HTTP statuses from 100 to 599", ErrInvalidArgument, field)
		}
		if len(bounds) == 2 {
			end, err := strconv.Atoi(strings.TrimSpace(bounds[1]))
			if err != nil || end < start || end > 599 {
				return fmt.Errorf("%w: %s contains an invalid range", ErrInvalidArgument, field)
			}
		}
	}
	return nil
}

func validateHTTPSEndpoint(value, field string, allowPath bool) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("%w: %s must be an absolute HTTP(S) URL without credentials, query, or fragment", ErrInvalidArgument, field)
	}
	if !allowPath && parsed.Path != "" && parsed.Path != "/" {
		return fmt.Errorf("%w: %s must not contain a path", ErrInvalidArgument, field)
	}
	return nil
}
