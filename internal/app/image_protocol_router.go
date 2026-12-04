package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

// imageProtocolRouter is the single public image entry point. OpenAI Images
// and Media2API Images deliberately share /v1/images/*; the system setting or
// Client Key protocol selector decides which request decoder owns the call,
// subject to the Client Key's protocol permissions.
//
// The selected principal is only used for dispatch. The target adapter still
// performs its own authentication and protocol authorization, so this router
// cannot weaken the normal per-adapter security checks. That second check also
// keeps the adapter's native error envelope intact.
type imageProtocolRouter struct {
	openAI          http.Handler
	platform        http.Handler
	auth            clienthttp.Authenticator
	logger          *slog.Logger
	defaultProtocol func(context.Context) string
}

func newImageProtocolRouter(
	openAI http.Handler,
	platform http.Handler,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
) (http.Handler, error) {
	return newImageProtocolRouterWithDefault(openAI, platform, authenticator, logger, nil)
}

func newImageProtocolRouterWithDefault(
	openAI http.Handler,
	platform http.Handler,
	authenticator clienthttp.Authenticator,
	logger *slog.Logger,
	defaultProtocol func(context.Context) string,
) (http.Handler, error) {
	if openAI == nil || platform == nil {
		return nil, &missingImageProtocolHandlerError{}
	}
	if authenticator == nil {
		return nil, &missingImageProtocolAuthenticatorError{}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &imageProtocolRouter{
		openAI:          openAI,
		platform:        platform,
		auth:            authenticator,
		logger:          logger,
		defaultProtocol: defaultProtocol,
	}, nil
}

// An explicit selector wins over the configured default, but never key permissions.
// Missing or invalid authentication uses the established OpenAI error response.
func (router *imageProtocolRouter) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if router == nil || router.openAI == nil {
		return
	}
	if router.platform == nil || router.auth == nil {
		router.openAI.ServeHTTP(writer, request)
		return
	}
	token, ok := bearerToken(request)
	if !ok {
		router.openAI.ServeHTTP(writer, request)
		return
	}
	principal, err := router.auth.Authenticate(request.Context(), token)
	if err != nil || principal.Validate() != nil {
		router.openAI.ServeHTTP(writer, request)
		return
	}
	values := request.Header.Values("X-Media2API-Protocol")
	if len(values) > 0 {
		if len(values) != 1 || (values[0] != "OPENAI" && values[0] != "MEDIA2API") {
			writer.Header().Set("Content-Type", "application/json")
			writer.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(writer).Encode(map[string]any{"error": map[string]string{
				"message": "X-Media2API-Protocol must be OPENAI or MEDIA2API and occur once",
				"type":    "invalid_request_error", "param": "X-Media2API-Protocol", "code": "invalid_protocol",
			}})
			return
		}
		if values[0] == "MEDIA2API" {
			router.platform.ServeHTTP(writer, request)
		} else {
			router.openAI.ServeHTTP(writer, request)
		}
		return
	}
	if media2APIOnly(principal) {
		router.platform.ServeHTTP(writer, request)
		return
	}
	if openAIOnly(principal) {
		router.openAI.ServeHTTP(writer, request)
		return
	}
	if router.defaultProtocol != nil && router.defaultProtocol(request.Context()) == "MEDIA2API" {
		router.platform.ServeHTTP(writer, request)
		return
	}
	router.openAI.ServeHTTP(writer, request)
}

func bearerToken(request *http.Request) (string, bool) {
	if request == nil {
		return "", false
	}
	values := request.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	parts := strings.Fields(values[0])
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func media2APIOnly(client intake.AuthenticatedClient) bool {
	if client.ProtocolMode != "SELECTED" {
		return false
	}
	return client.ProtocolAllowed("MEDIA2API") && !client.ProtocolAllowed("OPENAI")
}

func openAIOnly(client intake.AuthenticatedClient) bool {
	if client.ProtocolMode != "SELECTED" {
		return false
	}
	return client.ProtocolAllowed("OPENAI") && !client.ProtocolAllowed("MEDIA2API")
}

// Small private error types keep construction failures descriptive without
// exporting router implementation details from the app package.
type missingImageProtocolHandlerError struct{}

func (*missingImageProtocolHandlerError) Error() string {
	return "OpenAI Images and Media2API Images handlers are required"
}

type missingImageProtocolAuthenticatorError struct{}

func (*missingImageProtocolAuthenticatorError) Error() string {
	return "Client Key authenticator is required for shared image routing"
}
