package clienthttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/yukkcat/media2api/internal/media"
)

type protocolExtrasContextKey struct{}

// CaptureJSONParameters must run inside the body limit and byte admission
// middleware. The original byte lease remains held by that middleware even
// when the schema validator reads the sanitized replacement body.
func CaptureJSONParameters(protocol string, official func(string) bool, writeFailure func(http.ResponseWriter, *http.Request, error)) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var fields map[string]json.RawMessage
			if r.Body == nil {
				writeFailure(w, r, errors.New("request body is required"))
				return
			}
			decoder := json.NewDecoder(r.Body)
			if err := decoder.Decode(&fields); err != nil {
				writeFailure(w, r, err)
				return
			}
			if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
				if err == nil {
					err = errors.New("request body contains trailing JSON")
				}
				writeFailure(w, r, err)
				return
			}
			if fields == nil {
				writeFailure(w, r, errors.New("request body must be a JSON object"))
				return
			}
			known, extras, err := media.SplitProtocolParameters(protocol, fields, official)
			if err != nil {
				writeFailure(w, r, err)
				return
			}
			body, err := json.Marshal(known)
			if err != nil {
				writeFailure(w, r, err)
				return
			}
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
			r.ContentLength = int64(len(body))
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), protocolExtrasContextKey{}, extras)))
		})
	}
}

func ProtocolExtras(ctx context.Context) *media.ProtocolExtras {
	extras, _ := ctx.Value(protocolExtrasContextKey{}).(*media.ProtocolExtras)
	return extras.Clone()
}
