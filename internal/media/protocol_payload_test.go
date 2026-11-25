package media

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProtocolPayloadValidatesArtifactBindings(t *testing.T) {
	valid := &ProtocolPayload{Protocol: "GEMINI", Body: json.RawMessage(`{"candidates":[{"content":{"parts":[{"inlineData":{"data":""}}]}}]}`), Images: []ProtocolImageBinding{{Pointer: "/candidates/0/content/parts/0/inlineData/data", Index: 0}}}
	if err := valid.Validate(1); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ProtocolPayload){
		"index":            func(p *ProtocolPayload) { p.Images[0].Index = 1 },
		"missing pointer":  func(p *ProtocolPayload) { p.Images[0].Pointer = "/missing" },
		"invalid escape":   func(p *ProtocolPayload) { p.Images[0].Pointer = "/~2" },
		"duplicate":        func(p *ProtocolPayload) { p.Images = append(p.Images, p.Images[0]) },
		"scalar":           func(p *ProtocolPayload) { p.Body = json.RawMessage(`true`) },
		"trailing JSON":    func(p *ProtocolPayload) { p.Body = append(p.Body, []byte(` {}`)...) },
		"trailing invalid": func(p *ProtocolPayload) { p.Body = append(p.Body, 'x') },
		"empty":            func(p *ProtocolPayload) { p.Body = nil },
		"deep JSON": func(p *ProtocolPayload) {
			p.Body = json.RawMessage(strings.Repeat("[", 10001) + "0" + strings.Repeat("]", 10001))
		},
		"unknown protocol": func(p *ProtocolPayload) { p.Protocol = "CUSTOM" },
	} {
		t.Run(name, func(t *testing.T) {
			payload := valid.Clone()
			change(payload)
			if payload.Validate(1) == nil {
				t.Fatal("invalid payload was accepted")
			}
		})
	}
	if err := valid.Validate(1); err != nil {
		t.Fatalf("mutating clones changed original: %v", err)
	}
}

func TestProtocolPayloadRetainsAdmittedMetadataWithoutASecondByteLimit(t *testing.T) {
	signature := strings.Repeat("s", 2<<20)
	body, err := json.Marshal(map[string]any{"thoughtSignature": signature, "image": ""})
	if err != nil {
		t.Fatal(err)
	}
	payload := &ProtocolPayload{Protocol: "GEMINI", Body: body, Images: []ProtocolImageBinding{{Pointer: "/image", Index: 0}}}
	if err := payload.Validate(1); err != nil {
		t.Fatalf("admitted metadata was rejected: %v", err)
	}
	var restored struct {
		Signature string `json:"thoughtSignature"`
	}
	if err := json.Unmarshal(payload.Clone().Body, &restored); err != nil || restored.Signature != signature {
		t.Fatal("native signature did not survive validation and cloning")
	}
	payload.Images[0].Index = 1
	if err := payload.Validate(1); err == nil {
		t.Fatal("large metadata bypassed Artifact index validation")
	}
}

func TestProtocolPayloadMetadataOnlyAndStream(t *testing.T) {
	for _, payload := range []*ProtocolPayload{
		{Protocol: "GEMINI", Body: json.RawMessage(`{"promptFeedback":{"blockReason":"SAFETY"}}`)},
		{Protocol: "GEMINI", Stream: true, Body: json.RawMessage(`[{"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}]`)},
	} {
		if err := payload.Validate(0); err != nil {
			t.Fatal(err)
		}
		if !payload.VariableImageOutputs() {
			t.Fatal("Gemini output count must remain provider-selected")
		}
	}
}
