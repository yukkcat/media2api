package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultLoadtestURL              = "http://127.0.0.1:8080/v1/jobs"
	defaultLoadtestRequests         = 100
	defaultLoadtestConcurrency      = 10
	defaultLoadtestTimeout          = 30 * time.Second
	defaultLoadtestMaxResponseBytes = int64(1 << 20)
	maxLoadtestRequests             = 1_000_000
	maxLoadtestConcurrency          = 10_000
	maxLoadtestBodyBytes            = int64(1 << 20)
	maxLoadtestResponseBytes        = int64(64 << 20)
)

type headerFlags []string

func (headers *headerFlags) String() string {
	if headers == nil {
		return ""
	}
	return strings.Join(*headers, ",")
}

func (headers *headerFlags) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return fmt.Errorf("header must not be empty")
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("header must not contain CR or LF")
	}
	if headers != nil {
		*headers = append(*headers, value)
	}
	return nil
}

type loadtestConfig struct {
	URL             string
	Method          string
	Token           string
	AuthHeader      string
	BodyFile        string
	ContentType     string
	Requests        int
	Concurrency     int
	Timeout         time.Duration
	Headers         http.Header
	MaxResponseBody int64
	Report          string
}

func parseConfig(args []string, lookup func(string) (string, bool)) (loadtestConfig, error) {
	if lookup == nil {
		lookup = func(string) (string, bool) { return "", false }
	}
	config := loadtestConfig{
		URL:         envOrDefault(lookup, "MEDIA2API_LOADTEST_URL", defaultLoadtestURL),
		Method:      envOrDefault(lookup, "MEDIA2API_LOADTEST_METHOD", http.MethodPost),
		Token:       envOrDefault(lookup, "MEDIA2API_LOADTEST_TOKEN", ""),
		AuthHeader:  envOrDefault(lookup, "MEDIA2API_LOADTEST_AUTH_HEADER", "Authorization"),
		BodyFile:    envOrDefault(lookup, "MEDIA2API_LOADTEST_BODY_FILE", ""),
		ContentType: envOrDefault(lookup, "MEDIA2API_LOADTEST_CONTENT_TYPE", "application/json"),
		Report:      envOrDefault(lookup, "MEDIA2API_LOADTEST_REPORT", "text"),
	}
	var err error
	if config.Requests, err = intEnvOrDefault(lookup, "MEDIA2API_LOADTEST_REQUESTS", defaultLoadtestRequests); err != nil {
		return loadtestConfig{}, err
	}
	if config.Concurrency, err = intEnvOrDefault(lookup, "MEDIA2API_LOADTEST_CONCURRENCY", defaultLoadtestConcurrency); err != nil {
		return loadtestConfig{}, err
	}
	if config.Timeout, err = durationEnvOrDefault(lookup, "MEDIA2API_LOADTEST_TIMEOUT", defaultLoadtestTimeout); err != nil {
		return loadtestConfig{}, err
	}
	if config.MaxResponseBody, err = int64EnvOrDefault(lookup, "MEDIA2API_LOADTEST_MAX_RESPONSE_BYTES", defaultLoadtestMaxResponseBytes); err != nil {
		return loadtestConfig{}, err
	}

	var headers headerFlags
	set := flag.NewFlagSet("media2api-loadtest", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&config.URL, "url", config.URL, "target URL")
	set.StringVar(&config.Method, "method", config.Method, "HTTP method")
	set.StringVar(&config.Token, "token", config.Token, "raw Client Key; Authorization uses Bearer automatically")
	set.StringVar(&config.AuthHeader, "auth-header", config.AuthHeader, "header receiving --token")
	set.StringVar(&config.BodyFile, "body-file", config.BodyFile, "request body file; empty sends no body")
	set.StringVar(&config.ContentType, "content-type", config.ContentType, "Content-Type header")
	set.IntVar(&config.Requests, "requests", config.Requests, "planned request count")
	set.IntVar(&config.Concurrency, "concurrency", config.Concurrency, "maximum in-flight HTTP requests")
	set.DurationVar(&config.Timeout, "timeout", config.Timeout, "per-request timeout")
	set.Int64Var(&config.MaxResponseBody, "max-response-bytes", config.MaxResponseBody, "maximum response bytes consumed per request")
	set.StringVar(&config.Report, "report", config.Report, "text or json")
	set.Var(&headers, "header", "additional header in 'Name: value' form; repeatable")
	if err := set.Parse(args); err != nil {
		return loadtestConfig{}, err
	}
	if set.NArg() != 0 {
		return loadtestConfig{}, fmt.Errorf("unexpected arguments: %v", set.Args())
	}

	config.Method = strings.ToUpper(strings.TrimSpace(config.Method))
	config.URL = strings.TrimSpace(config.URL)
	config.AuthHeader = http.CanonicalHeaderKey(strings.TrimSpace(config.AuthHeader))
	config.ContentType = strings.TrimSpace(config.ContentType)
	config.Report = strings.ToLower(strings.TrimSpace(config.Report))
	if config.Method == "" {
		return loadtestConfig{}, fmt.Errorf("--method must not be empty")
	}
	parsed, err := url.Parse(config.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return loadtestConfig{}, fmt.Errorf("--url must be an http or https URL without userinfo")
	}
	if config.AuthHeader == "" {
		return loadtestConfig{}, fmt.Errorf("--auth-header must not be empty")
	}
	if !validHeaderName(config.AuthHeader) {
		return loadtestConfig{}, fmt.Errorf("--auth-header contains an invalid header name")
	}
	if config.ContentType == "" {
		return loadtestConfig{}, fmt.Errorf("--content-type must not be empty")
	}
	if strings.ContainsAny(config.ContentType, "\r\n") {
		return loadtestConfig{}, fmt.Errorf("--content-type must not contain CR or LF")
	}
	if strings.ContainsAny(config.Token, "\r\n") {
		return loadtestConfig{}, fmt.Errorf("--token must not contain CR or LF")
	}
	if config.Requests < 1 || config.Requests > maxLoadtestRequests {
		return loadtestConfig{}, fmt.Errorf("--requests must be between 1 and %d", maxLoadtestRequests)
	}
	if config.Concurrency < 1 || config.Concurrency > maxLoadtestConcurrency {
		return loadtestConfig{}, fmt.Errorf("--concurrency must be between 1 and %d", maxLoadtestConcurrency)
	}
	if config.Timeout <= 0 {
		return loadtestConfig{}, fmt.Errorf("--timeout must be positive")
	}
	if config.MaxResponseBody < 1 || config.MaxResponseBody > maxLoadtestResponseBytes {
		return loadtestConfig{}, fmt.Errorf("--max-response-bytes must be between 1 and %d", maxLoadtestResponseBytes)
	}
	if config.Report != "text" && config.Report != "json" {
		return loadtestConfig{}, fmt.Errorf("--report must be text or json")
	}

	config.Headers = make(http.Header, len(headers))
	for _, raw := range headers {
		name, value, found := strings.Cut(raw, ":")
		name = strings.TrimSpace(name)
		value = strings.TrimSpace(value)
		if !found || !validHeaderName(name) || value == "" {
			return loadtestConfig{}, fmt.Errorf("invalid --header %q; expected 'Name: value'", raw)
		}
		name = http.CanonicalHeaderKey(name)
		if strings.ContainsAny(name+value, "\r\n") {
			return loadtestConfig{}, fmt.Errorf("invalid --header %q; CR/LF is not allowed", raw)
		}
		config.Headers.Add(name, value)
	}
	return config, nil
}

func envOrDefault(lookup func(string) (string, bool), name, fallback string) string {
	if value, ok := lookup(name); ok && strings.TrimSpace(value) != "" {
		return value
	}
	return fallback
}

func intEnvOrDefault(lookup func(string) (string, bool), name string, fallback int) (int, error) {
	value, ok := lookup(name)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}
	return parsed, nil
}

func int64EnvOrDefault(lookup func(string) (string, bool), name string, fallback int64) (int64, error) {
	value, ok := lookup(name)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}
	return parsed, nil
}

func durationEnvOrDefault(lookup func(string) (string, bool), name string, fallback time.Duration) (time.Duration, error) {
	value, ok := lookup(name)
	if !ok || strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("parse %s: %w", name, err)
	}
	return parsed, nil
}

func validHeaderName(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9') {
			continue
		}
		switch character {
		case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		default:
			return false
		}
	}
	return true
}
