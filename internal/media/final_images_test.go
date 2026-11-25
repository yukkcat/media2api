package media

import (
	"encoding/json"
	"testing"
)

func TestFinalImageCountKeepsThoughtMediaButExcludesItFromDeliveries(t *testing.T) {
	for _, test := range []struct {
		name      string
		body      string
		stream    bool
		bindings  []ProtocolImageBinding
		artifacts int
		want      int
	}{
		{"thought and final", `{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"data":""}},{"thoughtSignature":"opaque","inlineData":{"data":""}}]}}]}`, false,
			[]ProtocolImageBinding{{"/candidates/0/content/parts/0/inlineData/data", 0}, {"/candidates/0/content/parts/1/inlineData/data", 1}}, 2, 1},
		{"thought only", `{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"data":""}}]}}]}`, false,
			[]ProtocolImageBinding{{"/candidates/0/content/parts/0/inlineData/data", 0}}, 1, 0},
		{"stream frames", `[{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"data":""}}]}}]},{"candidates":[{"content":{"parts":[{"inlineData":{"data":""}}]}},{"content":{"parts":[{"thought":false,"inline_data":{"data":""}}]}}]}]`, true,
			[]ProtocolImageBinding{{"/0/candidates/0/content/parts/0/inlineData/data", 0}, {"/1/candidates/0/content/parts/0/inlineData/data", 1}, {"/1/candidates/1/content/parts/0/inline_data/data", 2}}, 3, 2},
		{"legacy metadata only", `{"candidates":[{"content":{"parts":[{"text":"done"}]}}]}`, false, nil, 3, 3},
		{"blocked response", `{"promptFeedback":{"blockReason":"SAFETY"}}`, false, nil, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(test.body), Stream: test.stream, Images: test.bindings}
			before, _ := json.Marshal(payload)
			count, err := payload.FinalImageCount(test.artifacts)
			if err != nil || count != test.want {
				t.Fatalf("count=%d err=%v want=%d", count, err, test.want)
			}
			after, _ := json.Marshal(payload)
			if string(before) != string(after) {
				t.Fatal("delivery counting mutated the native response")
			}
		})
	}
}

func TestFinalImageCountRejectsAmbiguousMediaEvidence(t *testing.T) {
	for _, test := range []struct {
		name      string
		body      string
		bindings  []ProtocolImageBinding
		artifacts int
	}{
		{"malformed thought", `{"candidates":[{"content":{"parts":[{"thought":"true","inlineData":{"data":""}}]}}]}`,
			[]ProtocolImageBinding{{"/candidates/0/content/parts/0/inlineData/data", 0}}, 1},
		{"unknown structure", `{"other":{"inlineData":{"data":""}}}`,
			[]ProtocolImageBinding{{"/other/inlineData/data", 0}}, 1},
		{"unknown unbound structure", `{"other":{"inlineData":{"data":""}}}`, nil, 1},
		{"missing binding", `{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"data":""}}]}}]}`, nil, 1},
		{"unbound artifact", `{"candidates":[{"content":{"parts":[{"inlineData":{"data":""}}]}}]}`,
			[]ProtocolImageBinding{{"/candidates/0/content/parts/0/inlineData/data", 0}}, 2},
		{"out of range thought", `{"candidates":[{"content":{"parts":[{"thought":true,"inlineData":{"data":""}}]}}]}`,
			[]ProtocolImageBinding{{"/candidates/0/content/parts/0/inlineData/data", 1}}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload := &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(test.body), Images: test.bindings}
			if _, err := payload.FinalImageCount(test.artifacts); err == nil {
				t.Fatal("ambiguous image evidence was accepted as final output")
			}
		})
	}
}
