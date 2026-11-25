package gemini

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestChannelRulesPollKeepsAcceptedAndErrorsOutOfSuccess(t *testing.T) {
	imageBody := `{"candidates":[{"content":{"parts":[{"inlineData":{"data":"ZmFrZQ=="}}]}}]}`
	for _, tc := range []struct {
		name  string
		code  int
		body  string
		rules provider.ResponseRules
		want  provider.PollDisposition
	}{
		{"accepted image is pending", 202, imageBody, provider.ResponseRules{}, provider.PollPending},
		{"accepted task is pending", 202, `{"id":"task-one","status":"pending"}`, provider.ResponseRules{}, provider.PollPending},
		{"custom accepted failure", 202, imageBody, provider.ResponseRules{Mode: "custom", SuccessCodes: "200", FailureCodes: "202,400-599"}, provider.PollFailed},
		{"custom completed", 299, imageBody, provider.ResponseRules{Mode: "custom", SuccessCodes: "299", FailureCodes: "200,400-599"}, provider.PollCompleted},
		{"business error with output", 200, `{"error":{"message":"failed"},` + imageBody[1:], provider.ResponseRules{}, provider.PollFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			executor := newTestExecutor(t, server.URL, Config{PollPathTemplate: "/tasks/{id}"})
			snapshot := testSnapshot(media.OperationGenerate)
			snapshot.ResponseRules = tc.rules
			result := executor.Poll(provider.WithResponseRules(context.Background(), tc.rules), provider.OperationContext{Execution: snapshot, Remote: provider.RemoteOperation{ID: "task-one"}})
			if result.Disposition != tc.want {
				t.Fatalf("got %+v want %s", result, tc.want)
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
				t.Fatalf("unexpected requests: %d", calls)
			}
		})
	}
}
