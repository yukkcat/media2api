package provider

import (
	"context"
	"net/url"
	"strings"
	"time"
)

type HTTPExchangeCapture struct {
	TenantID, JobID, AttemptID, Operation string
	Recorder                              HTTPExchangeRecorder
}

type HTTPExchangeRecorder interface {
	RecordProviderHTTPExchange(context.Context, ProviderHTTPExchange) error
}

type ProviderHTTPExchange struct {
	TenantID, JobID, AttemptID, RequestID string
	Operation, Method, Path               string
	RequestContentType, RequestBody       string
	RequestBodyState                      string
	RequestHeaders                        map[string]string
	ResponseStatus                        *int
	ResponseContentType, ResponseBody     string
	ResponseBodyState                     string
	ResponseHeaders                       map[string]string
	CreatedAt                             time.Time
}

type httpExchangeCaptureKey struct{}

func WithHTTPExchangeCapture(ctx context.Context, capture HTTPExchangeCapture) context.Context {
	if ctx == nil || capture.Recorder == nil || capture.TenantID == "" || capture.JobID == "" || capture.AttemptID == "" {
		return ctx
	}
	return context.WithValue(ctx, httpExchangeCaptureKey{}, capture)
}

func HTTPExchangeCaptureFromContext(ctx context.Context) (HTTPExchangeCapture, bool) {
	if ctx == nil {
		return HTTPExchangeCapture{}, false
	}
	capture, ok := ctx.Value(httpExchangeCaptureKey{}).(HTTPExchangeCapture)
	return capture, ok && capture.Recorder != nil
}

func SafeProviderPath(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "/"
	}
	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	if len(path) > 2048 {
		path = path[:2048]
	}
	return strings.TrimSuffix(path, "?")
}
