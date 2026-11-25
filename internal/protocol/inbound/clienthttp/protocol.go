package clienthttp

import (
	"context"
	"encoding/json"
	"net/http"
)

type protocolContextKey struct{}

// ForProtocol binds the adapter identity before authentication and before any
// body parsing or input upload. A Key authorizes formats; routes select them.
func ForProtocol(protocol string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), protocolContextKey{}, protocol)))
	})
}

func writeProtocolForbidden(w http.ResponseWriter, protocol string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	var body any = map[string]any{"error": map[string]string{"code": "client_protocol_forbidden", "type": "permission_error", "message": "This Client Key does not allow the requested protocol"}}
	if protocol == "GEMINI" {
		body = map[string]any{"error": map[string]any{"code": 403, "status": "PERMISSION_DENIED", "message": "This Client Key does not allow Gemini"}}
	}
	_ = json.NewEncoder(w).Encode(body)
}
