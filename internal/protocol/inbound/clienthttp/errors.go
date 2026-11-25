package clienthttp

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/yukkcat/media2api/internal/intake"
)

// NormalizeErrorStatus keeps the status code supplied by the shared execution
// layer when it is a real HTTP error. Protocol adapters use this before
// selecting their generated response type or writing a fallback response.
// Invalid values use the caller's protocol-appropriate fallback; an invalid
// fallback itself becomes an internal server error.
func NormalizeErrorStatus(status, fallback int) int {
	if status >= http.StatusBadRequest && status <= 599 {
		return status
	}
	if fallback < http.StatusBadRequest || fallback > 599 {
		return http.StatusInternalServerError
	}
	return fallback
}

// IntakeFaultStatus gives the shared Intake fault kinds one HTTP mapping for
// every synchronous image protocol. Error envelopes and public type names
// remain owned by their respective protocols.
func IntakeFaultStatus(kind intake.FaultKind) int {
	switch kind {
	case intake.FaultBadRequest:
		return http.StatusBadRequest
	case intake.FaultUnauthorized:
		return http.StatusUnauthorized
	case intake.FaultConflict:
		return http.StatusConflict
	case intake.FaultUnprocessable:
		return http.StatusUnprocessableEntity
	case intake.FaultRateLimited:
		return http.StatusTooManyRequests
	case intake.FaultUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// WriteJSONError writes a protocol-specific error envelope while applying the
// common transport rules: a valid error status, JSON content type, optional
// request/job identifiers, and Retry-After in seconds.
//
// The body is intentionally any: callers own the wire contract for their
// protocol and must not be forced into a shared error schema.
func WriteJSONError(writer http.ResponseWriter, status int, body any, requestID string, retryAfter int, jobID string) error {
	status = NormalizeErrorStatus(status, http.StatusInternalServerError)
	writer.Header().Set("Content-Type", "application/json")
	if requestID != "" {
		writer.Header().Set("x-request-id", requestID)
	}
	if retryAfter > 0 {
		writer.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	if jobID != "" {
		writer.Header().Set("X-Media2API-Job-ID", jobID)
	}
	writer.WriteHeader(status)
	return json.NewEncoder(writer).Encode(body)
}
