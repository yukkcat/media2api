package artifactfetch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Reader is the remote-media boundary shared by input preparation, output
// materialization, Base64 projection and operator previews. It never receives
// provider credentials or execution plans. Callers own Body and validate the
// bytes against MediaType before publishing them.
type Reader interface {
	Open(context.Context, string) (Result, error)
}

// HTTPStatusError preserves the response status without retaining a signed
// media URL, response body, or other upstream secrets in a durable error.
type HTTPStatusError struct {
	StatusCode int
}

func (err *HTTPStatusError) Error() string {
	return fmt.Sprintf("%s: status %d", ErrHTTPStatus, err.StatusCode)
}

func (err *HTTPStatusError) Unwrap() error { return ErrHTTPStatus }

// IsRetryable classifies acquisition failures. Lifecycle owners apply their
// own attempt and elapsed-time budgets; the reader does not hide nested retries.
// Unknown I/O failures remain retryable within those budgets.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var status *HTTPStatusError
	if errors.As(err, &status) {
		return status.StatusCode == http.StatusRequestTimeout ||
			status.StatusCode == http.StatusTooEarly ||
			status.StatusCode == http.StatusTooManyRequests ||
			(status.StatusCode >= 500 && status.StatusCode <= 599)
	}
	for _, permanent := range []error{
		ErrInvalidConfiguration, ErrInvalidURL, ErrBlockedAddress,
		ErrTooManyRedirects, ErrUnsupportedMIME, ErrResponseTooLarge,
		ErrContentEncoding,
	} {
		if errors.Is(err, permanent) {
			return false
		}
	}
	return true
}

var _ Reader = (*Fetcher)(nil)
