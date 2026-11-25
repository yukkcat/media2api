package egress

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"golang.org/x/net/http/httpproxy"
)

type ProxyURLResolver func(context.Context) (string, error)

type Selector struct {
	URL    ProxyURLResolver
	OS     SystemProxyResolver
	Direct bool
}

type Route struct {
	ProxyURL *url.URL
	Source   string
}

func (selector Selector) Select(request *http.Request) (Route, error) {
	if request == nil || request.URL == nil {
		return Route{Source: "direct"}, nil
	}
	if selector.Direct {
		return Route{Source: "direct"}, nil
	}
	if selector.URL != nil {
		raw, err := selector.URL(request.Context())
		if err != nil {
			return Route{}, fmt.Errorf("resolve configured proxy: %w", err)
		}
		if strings.TrimSpace(raw) != "" {
			proxyURL, err := ParseProxyURL(raw)
			if err != nil {
				return Route{}, err
			}
			return Route{ProxyURL: proxyURL, Source: "application"}, nil
		}
	}
	if HasEnvironmentProxyFor(request) {
		proxyURL, err := ProxyFromEnvironment(request)
		if err != nil {
			return Route{}, err
		}
		if proxyURL == nil {
			return Route{Source: "environment-direct"}, nil
		}
		return Route{ProxyURL: proxyURL, Source: "environment"}, nil
	}
	resolver := selector.OS
	if resolver == nil {
		resolver = defaultSystemProxyResolver
	}
	proxyURL, err := resolver(request.Context(), request.URL)
	if err != nil {
		return Route{}, fmt.Errorf("resolve operating-system proxy: %w", err)
	}
	if proxyURL != nil {
		return Route{ProxyURL: proxyURL, Source: "system"}, nil
	}
	return Route{Source: "direct"}, nil
}

func ParseProxyURL(raw string) (*url.URL, error) {
	value := strings.TrimSpace(raw)
	parsed, err := url.Parse(value)
	if err != nil || parsed == nil || parsed.Hostname() == "" ||
		(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Opaque != "" {
		return nil, fmt.Errorf("proxy URL is invalid")
	}
	if parsed.Port() != "" {
		port, portErr := strconv.Atoi(parsed.Port())
		if portErr != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("proxy URL port is invalid")
		}
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5":
		parsed.Scheme = strings.ToLower(parsed.Scheme)
	case "socks5h":
		parsed.Scheme = "socks5"
	default:
		return nil, fmt.Errorf("proxy URL scheme must be http, https, socks5, or socks5h")
	}
	if parsed.Scheme == "socks5" && parsed.Port() == "" {
		return nil, fmt.Errorf("SOCKS5 proxy URL must include a port")
	}
	return parsed, nil
}

func HasEnvironmentProxyFor(request *http.Request) bool {
	if request == nil || request.URL == nil {
		return false
	}
	if environmentValue("ALL_PROXY", "all_proxy") != "" {
		return true
	}
	switch strings.ToLower(request.URL.Scheme) {
	case "http":
		return environmentValue("HTTP_PROXY", "http_proxy") != ""
	case "https":
		return environmentValue("HTTPS_PROXY", "https_proxy") != ""
	default:
		return false
	}
}

func ProxyFromEnvironment(request *http.Request) (*url.URL, error) {
	if request == nil || request.URL == nil {
		return nil, nil
	}
	config := httpproxy.FromEnvironment()
	proxy, err := config.ProxyFunc()(request.URL)
	if err != nil || proxy != nil {
		return proxy, err
	}
	allProxy := environmentValue("ALL_PROXY", "all_proxy")
	if allProxy == "" {
		return nil, nil
	}
	return (&httpproxy.Config{
		HTTPProxy:  allProxy,
		HTTPSProxy: allProxy,
		NoProxy:    config.NoProxy,
		CGI:        config.CGI,
	}).ProxyFunc()(request.URL)
}

func environmentValue(upper, lower string) string {
	if value := os.Getenv(lower); value != "" {
		return value
	}
	return os.Getenv(upper)
}
