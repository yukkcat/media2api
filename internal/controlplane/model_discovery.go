package controlplane

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

var (
	ErrModelDiscoveryUnsupported = errors.New("model discovery is unavailable for this protocol")
	ErrModelDiscoveryDisabled    = errors.New("channel or credential is disabled")
	ErrModelDiscoveryUpstream    = errors.New("upstream model discovery failed")
	ErrModelDiscoveryTarget      = errors.New("upstream model discovery target is not allowed")
	ErrModelDiscoveryUnavailable = errors.New("model discovery is temporarily unavailable")
)

// ModelDiscoveryTimeout bounds one operator-triggered upstream catalog read.
// It is shared by the control-plane deadline and the provider HTTP client so
// the transport cannot fail earlier than the advertised discovery timeout.
const ModelDiscoveryTimeout = time.Minute

// ModelDiscoveryFailureReason is a safe, operator-facing classification of an
// upstream catalog failure. It deliberately contains no URL, credential, or
// response-body data.
type ModelDiscoveryFailureReason string

const (
	ModelDiscoveryFailureDNS        ModelDiscoveryFailureReason = "dns"
	ModelDiscoveryFailureFakeIP     ModelDiscoveryFailureReason = "fake_ip"
	ModelDiscoveryFailureConnection ModelDiscoveryFailureReason = "connection"
	ModelDiscoveryFailureTimeout    ModelDiscoveryFailureReason = "timeout"
	ModelDiscoveryFailureHTTP       ModelDiscoveryFailureReason = "http"
	ModelDiscoveryFailureResponse   ModelDiscoveryFailureReason = "response"
	ModelDiscoveryFailureFormat     ModelDiscoveryFailureReason = "format"
)

// ModelDiscoveryFailure wraps ErrModelDiscoveryUpstream while retaining a
// bounded classification for the operator API. Never put upstream response
// bodies or credential material in this error.
type ModelDiscoveryFailure struct {
	Reason         ModelDiscoveryFailureReason
	UpstreamStatus int
}

func (failure *ModelDiscoveryFailure) Error() string {
	if failure == nil {
		return ErrModelDiscoveryUpstream.Error()
	}
	if failure.UpstreamStatus > 0 {
		return ErrModelDiscoveryUpstream.Error() + " (HTTP " + strconv.Itoa(failure.UpstreamStatus) + ")"
	}
	return ErrModelDiscoveryUpstream.Error()
}

func (failure *ModelDiscoveryFailure) Unwrap() error { return ErrModelDiscoveryUpstream }

func NewModelDiscoveryFailure(reason ModelDiscoveryFailureReason, status int) error {
	return &ModelDiscoveryFailure{Reason: reason, UpstreamStatus: status}
}

// ModelDiscoveryRequest references saved configuration only. It cannot supply
// an arbitrary URL, secret, provider path, or HTTP method.
type ModelDiscoveryRequest struct{ TenantID, ChannelID, CredentialID string }

// ModelDiscoveryTarget is short-lived credential material. Implementations
// must never log, cache, persist, or expose it through the operator response.
type ModelDiscoveryTarget struct {
	Protocol   string
	BaseURL    string
	APIKey     string
	Headers    http.Header
	APIVersion string
}

type DiscoveredModel struct {
	ID          string
	DisplayName string
}
type ModelDiscoveryResult struct {
	Models       []DiscoveredModel
	Protocol     string
	CredentialID string
	FetchedAt    time.Time
	Truncated    bool
}

type ModelDiscoveryResolver interface {
	ResolveModelDiscovery(context.Context, ModelDiscoveryRequest) (ModelDiscoveryTarget, error)
}
type ModelDiscoverer interface {
	DiscoverModels(context.Context, ModelDiscoveryTarget) (ModelDiscoveryResult, error)
}

// ModelDiscoveryManager is an explicit, bounded metadata-read exception to
// the operator's no-provider-I/O rule. It has no Job or route-write authority.
type ModelDiscoveryManager struct {
	resolver   ModelDiscoveryResolver
	discoverer ModelDiscoverer
}

func NewModelDiscoveryManager(resolver ModelDiscoveryResolver, discoverer ModelDiscoverer) (*ModelDiscoveryManager, error) {
	if resolver == nil || discoverer == nil {
		return nil, ErrModelDiscoveryUnavailable
	}
	return &ModelDiscoveryManager{resolver: resolver, discoverer: discoverer}, nil
}

func (manager *ModelDiscoveryManager) DiscoverModels(ctx context.Context, request ModelDiscoveryRequest) (ModelDiscoveryResult, error) {
	if manager == nil || manager.resolver == nil || manager.discoverer == nil {
		return ModelDiscoveryResult{}, ErrModelDiscoveryUnavailable
	}
	if ctx == nil || request.TenantID == "" || request.ChannelID == "" || request.CredentialID == "" {
		return ModelDiscoveryResult{}, ErrInvalidArgument
	}
	ctx, cancel := context.WithTimeout(ctx, ModelDiscoveryTimeout)
	defer cancel()
	target, err := manager.resolver.ResolveModelDiscovery(ctx, request)
	if err != nil {
		return ModelDiscoveryResult{}, err
	}
	if target.Protocol != "OPENAI" && target.Protocol != "MEDIA2API" && target.Protocol != "GEMINI" {
		return ModelDiscoveryResult{}, ErrModelDiscoveryUnsupported
	}
	result, err := manager.discoverer.DiscoverModels(ctx, target)
	if err != nil {
		return ModelDiscoveryResult{}, err
	}
	result.Protocol = target.Protocol
	result.CredentialID = request.CredentialID
	result.FetchedAt = time.Now().UTC()
	return result, nil
}
