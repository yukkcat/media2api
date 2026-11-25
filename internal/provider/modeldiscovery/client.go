// Package modeldiscovery reads model catalogs only. It cannot submit media
// requests and has no execution, routing, storage, or persistence dependency.
package modeldiscovery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/egress"
)

const (
	maxBytes  = 2 << 20
	maxModels = 500
	maxPages  = 5
)

type Config struct {
	Egress *egress.Factory
}
type Client struct {
	egress *egress.Factory
}

func New(config Config) (*Client, error) {
	if config.Egress == nil {
		config.Egress = egress.NewFactory(egress.Selector{})
	}
	return &Client{egress: config.Egress}, nil
}

func (client *Client) DiscoverModels(parent context.Context, target controlplane.ModelDiscoveryTarget) (controlplane.ModelDiscoveryResult, error) {
	if client == nil || client.egress == nil || parent == nil {
		return controlplane.ModelDiscoveryResult{}, controlplane.ErrModelDiscoveryUnavailable
	}
	ctx, cancel := context.WithTimeout(parent, controlplane.ModelDiscoveryTimeout)
	defer cancel()
	endpoint, err := modelsURL(target)
	if err != nil {
		return controlplane.ModelDiscoveryResult{}, err
	}
	requestForRoute, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return controlplane.ModelDiscoveryResult{}, controlplane.ErrModelDiscoveryTarget
	}
	route, routeErr := client.egress.Select(requestForRoute)
	if routeErr != nil {
		return controlplane.ModelDiscoveryResult{}, classifyRequestError(routeErr)
	}
	httpClient := client.egress.ClientForRoute(route, egress.ClientOptions{
		Timeout: controlplane.ModelDiscoveryTimeout,
		Transport: egress.TransportOptions{
			DisableKeepAlives:      true,
			DisableCompression:     true,
			TLSHandshakeTimeout:    controlplane.ModelDiscoveryTimeout,
			ResponseHeaderTimeout:  controlplane.ModelDiscoveryTimeout,
			MaxResponseHeaderBytes: 32 << 10,
		},
	})
	headers := target.Headers.Clone()
	if headers == nil {
		headers = make(http.Header)
	}
	if target.APIKey != "" {
		if (target.Protocol == "OPENAI" || target.Protocol == "MEDIA2API") && headers.Get("Authorization") == "" {
			headers.Set("Authorization", "Bearer "+target.APIKey)
		}
		if target.Protocol == "GEMINI" && headers.Get("Authorization") == "" && headers.Get("x-goog-api-key") == "" {
			headers.Set("x-goog-api-key", target.APIKey)
		}
	}
	headers.Set("Accept", "application/json")
	headers.Set("User-Agent", "media2api/model-discovery")
	if target.Protocol == "MEDIA2API" {
		headers.Set("X-Media2API-Protocol", "MEDIA2API")
	}
	result := controlplane.ModelDiscoveryResult{Models: make([]controlplane.DiscoveredModel, 0)}
	seenModels, seenPages := map[string]bool{}, map[string]bool{}
	remaining := int64(maxBytes)
	for page := 0; page < maxPages; page++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
		if err != nil {
			return controlplane.ModelDiscoveryResult{}, controlplane.ErrModelDiscoveryTarget
		}
		request.Header = headers.Clone()
		response, err := httpClient.Do(request)
		if err != nil {
			return controlplane.ModelDiscoveryResult{}, classifyRequestError(err)
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close() // The upstream HTTP error is already authoritative.
			return controlplane.ModelDiscoveryResult{}, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureHTTP, response.StatusCode)
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, remaining+1))
		closeErr := response.Body.Close()
		if readErr != nil || closeErr != nil || int64(len(body)) > remaining {
			return controlplane.ModelDiscoveryResult{}, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureResponse, 0)
		}
		remaining -= int64(len(body))
		models, next, hasMore, err := decodeModels(target.Protocol, body)
		if err != nil {
			return controlplane.ModelDiscoveryResult{}, err
		}
		for _, model := range models {
			if seenModels[model.ID] {
				continue
			}
			if len(result.Models) == maxModels {
				result.Truncated = true
				break
			}
			seenModels[model.ID] = true
			result.Models = append(result.Models, model)
		}
		if result.Truncated {
			break
		}
		if next == "" {
			result.Truncated = hasMore
			break
		}
		if page == maxPages-1 || remaining == 0 || seenPages[next] {
			result.Truncated = true
			break
		}
		seenPages[next] = true
		query := endpoint.Query()
		query.Set("pageToken", next)
		endpoint.RawQuery = query.Encode()
	}
	sort.Slice(result.Models, func(i, j int) bool { return result.Models[i].ID < result.Models[j].ID })
	return result, nil
}

func modelsURL(target controlplane.ModelDiscoveryTarget) (*url.URL, error) {
	base := strings.TrimSpace(target.BaseURL)
	switch target.Protocol {
	case "OPENAI":
		if base == "" {
			base = "https://api.openai.com/v1"
		}
	case "GEMINI":
		if base == "" {
			base = "https://generativelanguage.googleapis.com"
		}
	case "MEDIA2API":
		if base == "" {
			return nil, controlplane.ErrModelDiscoveryTarget
		}
	default:
		return nil, controlplane.ErrModelDiscoveryUnsupported
	}
	parsed, err := url.Parse(base)
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" || parsed.RawPath != "" {
		return nil, controlplane.ErrModelDiscoveryTarget
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if target.Protocol == "GEMINI" {
		version := target.APIVersion
		if version == "" {
			version = "v1beta"
		}
		if version != "v1" && version != "v1beta" && version != "v1alpha" {
			return nil, controlplane.ErrModelDiscoveryTarget
		}
		parsed.Path += "/" + version
		parsed.RawQuery = "pageSize=100"
	}
	parsed.Path += "/models"
	return parsed, nil
}

func decodeModels(protocol string, body []byte) ([]controlplane.DiscoveredModel, string, bool, error) {
	var document struct {
		Data *[]struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
		Models *[]struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
		} `json:"models"`
		NextPageToken string `json:"nextPageToken"`
		HasMore       bool   `json:"has_more"`
	}
	if json.Unmarshal(body, &document) != nil {
		return nil, "", false, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFormat, 0)
	}
	models := make([]controlplane.DiscoveredModel, 0)
	if protocol == "OPENAI" || protocol == "MEDIA2API" {
		if document.Data == nil {
			return nil, "", false, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFormat, 0)
		}
		for _, model := range *document.Data {
			models = append(models, controlplane.DiscoveredModel{ID: model.ID, DisplayName: model.DisplayName})
		}
	} else {
		if document.Models == nil {
			return nil, "", false, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFormat, 0)
		}
		for _, model := range *document.Models {
			models = append(models, controlplane.DiscoveredModel{ID: strings.TrimPrefix(model.Name, "models/"), DisplayName: model.DisplayName})
		}
	}
	for _, model := range models {
		if !safeText(model.ID, 256, false) || !safeText(model.DisplayName, 256, true) {
			return nil, "", false, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFormat, 0)
		}
	}
	if !safeText(document.NextPageToken, 2048, true) {
		return nil, "", false, controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFormat, 0)
	}
	if protocol == "OPENAI" || protocol == "MEDIA2API" {
		return models, "", document.HasMore, nil
	}
	return models, document.NextPageToken, false, nil
}

func safeText(value string, limit int, optional bool) bool {
	if (!optional && value == "") || len(value) > limit || value != strings.TrimSpace(value) {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

func classifyRequestError(err error) error {
	if err == nil {
		return controlplane.ErrModelDiscoveryUpstream
	}
	if errors.Is(err, egress.ErrFakeIP) {
		return controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureFakeIP, 0)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureTimeout, 0)
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureTimeout, 0)
	}
	return controlplane.NewModelDiscoveryFailure(controlplane.ModelDiscoveryFailureConnection, 0)
}
