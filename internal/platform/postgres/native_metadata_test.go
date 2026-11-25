package postgres

import (
	"strings"
	"testing"
)

func TestDurableCompletionAcceptsAdmittedLargeNativeMetadata(t *testing.T) {
	signature := strings.Repeat("s", 2<<20)
	payload := []byte(`{"result":{"artifacts":[{}],"native_response":{"protocol":"GEMINI","body":{"candidates":[{"content":{"parts":[{"thoughtSignature":"` + signature + `","inlineData":{"data":""}}]},"finishReason":"STOP"}]},"images":[{"pointer":"/candidates/0/content/parts/0/inlineData/data","index":0}]}}}`)
	if err := validateDurableCompletion(payload, "GEMINI"); err != nil {
		t.Fatalf("durable completion rejected admitted metadata: %v", err)
	}
}
