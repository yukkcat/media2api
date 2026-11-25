package clienthttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParameterCaptureRetainsAdmissionUntilHandlerReturns(t *testing.T) {
	for _, chunked := range []bool{false, true} {
		name := "known length"
		if chunked {
			name = "chunked"
		}
		t.Run(name, func(t *testing.T) {
			const body = `{"model":"gpt-image-2","hint":9007199254740993}`
			// Leave room for the decoder's final EOF read, but not a second body.
			admission, err := NewBodyAdmission(int64(len(body)+1), 1024)
			if err != nil {
				t.Fatal(err)
			}
			gate, err := admission.Middleware(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
			if err != nil {
				t.Fatal(err)
			}
			secondCalls := 0
			second := gate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				secondCalls++
				w.WriteHeader(http.StatusNoContent)
			}))
			capture := CaptureJSONParameters("OPENAI", func(name string) bool { return name == "model" }, func(w http.ResponseWriter, _ *http.Request, err error) {
				t.Errorf("parameter capture failed: %v", err)
				w.WriteHeader(http.StatusBadRequest)
			})
			first := gate(capture(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var known map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&known); err != nil {
					t.Fatal(err)
				}
				_ = r.Body.Close()
				extras := ProtocolExtras(r.Context())
				if len(known) != 1 || extras == nil || string(extras.Fields["hint"]) != "9007199254740993" {
					t.Fatalf("capture changed parameters: known=%s extras=%+v", known, extras)
				}
				response := httptest.NewRecorder()
				second.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/second", strings.NewReader("1234")))
				if response.Code != http.StatusServiceUnavailable || secondCalls != 0 {
					t.Fatalf("body replacement released admission early: status=%d calls=%d", response.Code, secondCalls)
				}
				w.WriteHeader(http.StatusNoContent)
			})))
			request := httptest.NewRequest(http.MethodPost, "/first", io.NopCloser(strings.NewReader(body)))
			request.ContentLength = int64(len(body))
			if chunked {
				request.ContentLength = -1
			}
			response := httptest.NewRecorder()
			first.ServeHTTP(response, request)
			if response.Code != http.StatusNoContent {
				t.Fatalf("first status=%d", response.Code)
			}
			secondResponse := httptest.NewRecorder()
			second.ServeHTTP(secondResponse, httptest.NewRequest(http.MethodPost, "/second", strings.NewReader("1234")))
			if secondResponse.Code != http.StatusNoContent || secondCalls != 1 || admission.inFlight.Load() != 0 {
				t.Fatalf("admission leaked after return: status=%d calls=%d held=%d", secondResponse.Code, secondCalls, admission.inFlight.Load())
			}
		})
	}
}
