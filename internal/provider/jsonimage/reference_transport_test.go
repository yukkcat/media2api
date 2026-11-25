package jsonimage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
)

func TestAutomaticTransportSignsBase64OriginArtifactForURLOnlyProvider(t *testing.T) {
	for _, mode := range []string{"AUTO", "URL", "", "BASE64"} {
		t.Run("transport="+mode, func(t *testing.T) {
			s := snapshot(t, Jimeng, "OPENAI", 1)
			s.Request.Inputs[0].SourceFormat = "BASE64"
			s.ProcessingPolicy.Media.ReferenceTransport = mode
			var body map[string]any
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"code":10000,"data":{"task_id":"remote-task"}}`)
			}))
			defer server.Close()
			resolver := &jimengInputURLs{}
			e, err := New(Config{Vendor: Jimeng, BaseURL: server.URL, Signing: jimengCredentials(), InputResolver: resolver})
			if err != nil {
				t.Fatal(err)
			}
			got := e.Submit(context.Background(), s)
			if mode == "" || mode == "BASE64" {
				if got.Disposition != provider.SubmissionNotSent || calls != 0 || len(resolver.ids) != 0 {
					t.Fatalf("incompatible or historical bytes input reached I/O: %+v calls=%d ids=%v", got, calls, resolver.ids)
				}
				return
			}
			if got.Disposition != provider.SubmissionAccepted || calls != 1 {
				t.Fatalf("submit=%+v failure=%+v calls=%d", got, got.Failure, calls)
			}
			raw, _ := json.Marshal(body)
			if !strings.Contains(string(raw), "https://stored.example/artifact-0?signed=mock") || len(resolver.ids) != 1 || len(resolver.readers) != 0 {
				t.Fatalf("URL-only provider did not use authorized signing: %s ids=%v readers=%d", raw, resolver.ids, len(resolver.readers))
			}
		})
	}
}

func TestAutomaticURLTransportDoesNotSubmitWhenSigningUnavailable(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls++ }))
	defer server.Close()
	s := snapshot(t, Jimeng, "OPENAI", 1)
	s.Request.Inputs[0].SourceFormat = "BASE64"
	s.ProcessingPolicy.Media.ReferenceTransport = "AUTO"
	resolver := &jimengInputURLs{fail: true}
	e, err := New(Config{Vendor: Jimeng, BaseURL: server.URL, Signing: jimengCredentials(), InputResolver: resolver})
	if err != nil {
		t.Fatal(err)
	}
	got := e.Submit(context.Background(), s)
	if got.Disposition != provider.SubmissionNotSent || got.Failure == nil || calls != 0 || len(resolver.readers) != 0 {
		t.Fatalf("failed signing fell back to an unsupported transport: %+v calls=%d", got, calls)
	}
}
