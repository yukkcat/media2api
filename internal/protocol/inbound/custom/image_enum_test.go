package custom

import (
	"encoding/json"
	"testing"
)

func TestImageRequestEnumsPreserveScopedValuesAndAbsence(t *testing.T) {
	n, err := compileImageRequest(RequestMapping{ImageContract: json.RawMessage(`{"items":{"$for_each":{"path":"input.images","item":{"role":{"$enum":{"ref":"item.role","cases":[{"from":"img","to":"source"},{"from":"ref","to":"reference"}]}},"quality":{"$omit_if_missing":{"$enum":{"ref":"item.quality","cases":[{"from":false,"to":0},{"from":null,"to":false}]}}}}}}}`)})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := decodeJSONValue([]byte(`{"images":[{"role":"img","quality":false},{"role":"ref","quality":null},{"role":"img"}]}`))
	out, _, err := n.eval(&renderContext{inbound: body.(map[string]any)})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(out)
	if string(raw) != `{"items":[{"quality":0,"role":"source"},{"quality":false,"role":"reference"},{"role":"source"}]}` {
		t.Fatalf("wrong mapping: %s", raw)
	}
	body = map[string]any{"images": []any{map[string]any{"role": "unknown"}}}
	if _, _, err := n.eval(&renderContext{inbound: body.(map[string]any)}); err == nil {
		t.Fatal("unknown enum omitted")
	}
	if _, err := compileImageRequest(RequestMapping{ImageContract: json.RawMessage(`{"$enum":{"ref":"item.role","cases":[{"from":"img","to":"source"}]}}`)}); err == nil {
		t.Fatal("out-of-scope enum accepted")
	}
}
