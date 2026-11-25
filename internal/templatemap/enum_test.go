package templatemap

import (
	"encoding/json"
	"strings"
	"testing"
)

func compile(t *testing.T, raw string) *Enum {
	t.Helper()
	v, err := decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	e, err := CompileEnum(v, 0, new(int))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestEnumPreservesTypesPrecisionAndLiteralOutputs(t *testing.T) {
	e := compile(t, `{"ref":"input.value","cases":[{"from":1,"to":9007199254740993},{"from":"1","to":{"$ref":"never.executed"}},{"from":false,"to":0},{"from":null,"to":false},{"from":{"profile":"q","version":"1","value":"high"},"to":"hd"}]}`)
	for _, tc := range []struct{ in, out string }{{`1.0`, `9007199254740993`}, {`1e0`, `9007199254740993`}, {`"1"`, `{"$ref":"never.executed"}`}, {`false`, `0`}, {`null`, `false`}, {`{"value":"high","version":"1","profile":"q"}`, `"hd"`}} {
		v, _ := decode([]byte(tc.in))
		got, err := e.Apply(v)
		raw, _ := json.Marshal(got)
		if err != nil || string(raw) != tc.out {
			t.Fatalf("%s => %s, %v", tc.in, raw, err)
		}
	}
	for _, raw := range []string{`9007199254740992`, `"unknown"`, `{"profile":"q","version":"2","value":"high"}`, `1e999999999`} {
		v, _ := decode([]byte(raw))
		if _, err := e.Apply(v); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}

func TestEnumRejectsAmbiguityAndUnboundedDefinitions(t *testing.T) {
	for _, raw := range []string{
		`{"ref":"input.x","cases":[]}`, `{"ref":"input.x","cases":[{"from":1,"to":1},{"from":1.0,"to":2}]}`,
		`{"ref":"input.x","cases":[{"from":0}]}`, `{"ref":"input.x","cases":[{"from":0,"to":1}],"default":0}`,
		`{"ref":"input.x","cases":[{"from":0,"to":` + strings.Repeat("[", 17) + `0` + strings.Repeat("]", 17) + `}]}`,
		`{"ref":"input.x","cases":[` + strings.Repeat(`{"from":0,"to":1},`, 64) + `{"from":1,"to":1}]}`,
	} {
		v, err := decode([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := CompileEnum(v, 0, new(int)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	e := compile(t, `{"ref":"input.x","cases":[{"from":"a","to":{"value":1}}]}`)
	first, _ := e.Apply("a")
	first.(map[string]any)["value"] = 9
	second, _ := e.Apply("a")
	if second.(map[string]any)["value"] != json.Number("1") {
		t.Fatal("compiled mapping was mutated")
	}
}
