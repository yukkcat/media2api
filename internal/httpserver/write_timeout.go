package httpserver

import (
	"errors"
	"net/http"
	"time"
)

const responseWriteTimeout = 60 * time.Second

// Bounded writes protect completed image buffers from clients that stop reading.
// The deadline starts at each write/flush, not at request arrival, so a long
// generation or a quiet SSE interval does not consume the response's IO budget.
func boundResponseWrites(timeout time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(&boundedResponseWriter{ResponseWriter: w, timeout: timeout}, r)
		})
	}
}

type boundedResponseWriter struct {
	http.ResponseWriter
	timeout time.Duration
}

func (writer *boundedResponseWriter) Unwrap() http.ResponseWriter { return writer.ResponseWriter }

func (writer *boundedResponseWriter) deadline() error {
	err := http.NewResponseController(writer.ResponseWriter).SetWriteDeadline(time.Now().Add(writer.timeout))
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

func (writer *boundedResponseWriter) WriteHeader(status int) {
	if writer.deadline() == nil {
		writer.ResponseWriter.WriteHeader(status)
	}
}

func (writer *boundedResponseWriter) Write(body []byte) (int, error) {
	if err := writer.deadline(); err != nil {
		return 0, err
	}
	return writer.ResponseWriter.Write(body)
}

func (writer *boundedResponseWriter) FlushError() error {
	if err := writer.deadline(); err != nil {
		return err
	}
	controller := http.NewResponseController(writer.ResponseWriter)
	if err := controller.Flush(); err != nil {
		return err
	}
	// HTTP/2 enforces write deadlines with a stream timer, including while the
	// handler is idle. The flushed bytes no longer need a deadline; the next
	// write or flush establishes its own budget.
	err := controller.SetWriteDeadline(time.Time{})
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}

func (writer *boundedResponseWriter) Flush() { _ = writer.FlushError() }
