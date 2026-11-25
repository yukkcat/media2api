package template

import (
	"strconv"
	"testing"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func TestTemplateFailureUsesSharedHTTPDiagnosticsAndValidOutcomes(t *testing.T) {
	for _, status := range []int{401, 408, 429, 502} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			x := httpx.Exchange{StatusCode: status, Stage: provider.ExchangeResponseCompleted, Body: []byte(`{"error":{"message":"Unsupported image request"}}`)}
			result := (&Executor{}).submitResponseOutcome(x, testSnapshot(testRequest()), ResponseMapping{})
			if err := result.Validate(); err != nil {
				t.Fatal(err)
			}
			if result.Failure.PublicStatus != status || result.Failure.PublicMessage != "Unsupported image request" {
				t.Fatalf("failure = %+v", result.Failure)
			}
			if (status == 408 || status >= 500) && result.Disposition != provider.SubmissionAmbiguous {
				t.Fatalf("uncertain liability lost: %+v", result)
			}
		})
	}
}

func TestTemplateMappedBusinessErrorIsRedactedAndNotResubmitted(t *testing.T) {
	x := httpx.Exchange{StatusCode: 200, Stage: provider.ExchangeResponseCompleted, Body: []byte(`{"fault":{"kind":"invalid_size","description":"Unsupported resolution api_key=private-credential"}}`)}
	mapping := ResponseMapping{Error: &ErrorMapping{CodePath: "fault.kind", MessagePath: "fault.description"}}
	result := (&Executor{}).submitResponseOutcome(x, testSnapshot(testRequest()), mapping)
	if err := result.Validate(); err != nil {
		t.Fatal(err)
	}
	if result.Failure.PublicStatus != 502 || result.Failure.PublicMessage != "Unsupported resolution [redacted]" || result.Failure.Message != result.Failure.PublicMessage {
		t.Fatalf("mapped diagnostic = %+v", result.Failure)
	}
	if result.Disposition != provider.SubmissionAmbiguous || result.Failure.Retry != provider.RetryReconcile || result.Failure.Liability != provider.LiabilityConfirmed {
		t.Fatalf("unsafe failure outcome: %+v", result)
	}
}
