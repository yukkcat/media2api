package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestChannelResponseRulesWithMockHTTP(t *testing.T) {
	imageBody := `{"data":[{"url":"https://provider.example/output.png"}]}`
	for _, tc := range []struct {
		name  string
		code  int
		body  string
		rules provider.ResponseRules
		want  provider.SubmissionDisposition
	}{
		{"default success", 200, imageBody, provider.ResponseRules{}, provider.SubmissionCompleted},
		{"custom success preserves body parsing", 299, imageBody, provider.ResponseRules{Mode: "custom", SuccessCodes: "299", FailureCodes: "200,400-599"}, provider.SubmissionCompleted},
		{"custom 500 success parses result", 500, imageBody, provider.ResponseRules{Mode: "custom", SuccessCodes: "200-299,500", FailureCodes: "400-499,501-599"}, provider.SubmissionCompleted},
		{"custom 200 failure", 200, imageBody, provider.ResponseRules{Mode: "custom", SuccessCodes: "201-299", FailureCodes: "200,400-599"}, provider.SubmissionRejected},
		{"business error with 200", 200, `{"error":{"message":"bad input"}}`, provider.ResponseRules{}, provider.SubmissionAmbiguous},
		{"business error cannot hide behind output", 200, `{"error":{"message":"bad input"},"data":[{"url":"https://provider.example/output.png"}]}`, provider.ResponseRules{}, provider.SubmissionAmbiguous},
		{"202 task", 202, `{"id":"task-1","status":"pending"}`, provider.ResponseRules{}, provider.SubmissionAccepted},
		{"202 output is not completed", 202, imageBody, provider.ResponseRules{}, provider.SubmissionAmbiguous},
		{"custom success without output", 299, `{}`, provider.ResponseRules{Mode: "custom", SuccessCodes: "200-299", FailureCodes: "400-599"}, provider.SubmissionAmbiguous},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			executor := newTestExecutor(t, server.URL, Config{})
			snapshot := testSnapshot(media.OperationGenerate)
			snapshot.ResponseRules = tc.rules
			result := executor.Submit(provider.WithResponseRules(context.Background(), snapshot.ResponseRules), snapshot)
			if result.Disposition != tc.want {
				t.Fatalf("got %+v; want %s", result, tc.want)
			}
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if result.Completion != nil {
				for _, output := range result.Completion.Outputs {
					if output.Inline != nil {
						_ = output.Inline.Close()
					}
				}
			}
			if calls != 1 {
				t.Fatalf("rule caused %d requests", calls)
			}
		})
	}
}
