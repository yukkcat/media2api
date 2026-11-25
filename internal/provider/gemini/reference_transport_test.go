package gemini

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestAutomaticTransportConvertsURLOriginArtifactForGemini(t *testing.T) {
	for _, mode := range []string{"AUTO", "BASE64", "", "URL"} {
		t.Run("transport="+mode, func(t *testing.T) {
			var body string
			calls, reads := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				raw, _ := io.ReadAll(r.Body)
				body = string(raw)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"candidates":[{"content":{"parts":[{"inlineData":{"mimeType":"image/png","data":"b3V0"}}]},"finishReason":"STOP"}]}`)
			}))
			defer server.Close()
			resolver := inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (Input, error) {
				reads++
				if ref.ArtifactID != "prepared-url-image" {
					t.Errorf("unexpected input: %+v", ref)
				}
				return Input{MediaType: "image/png", Reader: io.NopCloser(strings.NewReader("verified stored image"))}, nil
			})
			s := testSnapshot(media.OperationEdit)
			s.Request.Inputs = []media.ArtifactReference{{ArtifactID: "prepared-url-image", MediaType: "image/png", SourceFormat: "URL"}}
			if err := s.Request.BindImageContract("MEDIA2API"); err != nil {
				t.Fatal(err)
			}
			s.ProcessingPolicy.Media.ReferenceTransport = mode
			got := newTestExecutor(t, server.URL, Config{InputResolver: resolver}).Submit(context.Background(), s)
			if mode == "" || mode == "URL" {
				if got.Disposition != provider.SubmissionNotSent || calls != 0 || reads != 0 {
					t.Fatalf("incompatible or historical URL input reached I/O: %+v calls=%d reads=%d", got, calls, reads)
				}
				return
			}
			if got.Disposition != provider.SubmissionCompleted || got.Completion == nil {
				t.Fatalf("submit=%+v failure=%+v", got, got.Failure)
			}
			for _, output := range got.Completion.Outputs {
				if output.Inline != nil {
					_ = output.Inline.Close()
				}
			}
			if calls != 1 || reads != 1 || !strings.Contains(body, base64.StdEncoding.EncodeToString([]byte("verified stored image"))) || !strings.Contains(body, "inlineData") {
				t.Fatalf("automatic URL to inline data failed: %s calls=%d reads=%d", body, calls, reads)
			}
			if s.Request.Inputs[0].SourceFormat != "URL" {
				t.Fatal("mutated caller input metadata")
			}
		})
	}
}
