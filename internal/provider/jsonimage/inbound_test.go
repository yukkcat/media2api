package jsonimage

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func assertJSONValueEqual(t *testing.T, field string, got any, want json.RawMessage) {
	t.Helper()
	actual, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	decode := func(raw []byte) any {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	if !reflect.DeepEqual(decode(actual), decode(want)) {
		t.Fatalf("%s changed: %s != %s", field, actual, want)
	}
}

func applyPassthrough(t *testing.T, request media.Request, target Vendor, body map[string]any) map[string]any {
	t.Helper()
	snapshot := provider.ExecutionSnapshot{Request: request}
	snapshot.ProcessingPolicy.Request.Passthrough = true
	result, err := provider.ApplyRequestBody(snapshot, target.Protocol(), body)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestVendorOptionsRoundTripThroughFrozenIR(t *testing.T) {
	for _, v := range []Vendor{Qwen, Seedream, Grok} {
		t.Run(string(v), func(t *testing.T) {
			var body map[string]json.RawMessage
			raw := `{"model":"public","prompt":"cat","watermark":false,"future_zero":0,"future_null":null,"future_nested":{"seed":9007199254740993,"list":[false,0,null]},"size":"future-size"}`
			if err := json.Unmarshal([]byte(raw), &body); err != nil {
				t.Fatal(err)
			}
			r, err := v.DecodeRequest(body, nil)
			if err != nil {
				t.Fatal(err)
			}
			if r.NativeRequest != nil || r.ImageContract == nil {
				t.Fatal("request bypasses IR")
			}
			frozen, _ := json.Marshal(r)
			var restored media.Request
			if err := json.Unmarshal(frozen, &restored); err != nil {
				t.Fatal(err)
			}
			s := provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: v.AdapterRevision(), UpstreamModelID: "upstream", Request: restored}
			p, err := v.project(s)
			if err != nil {
				t.Fatal(err)
			}
			p.body = applyPassthrough(t, restored, v, p.body)
			for _, key := range []string{"watermark", "future_zero", "future_null", "future_nested", "size"} {
				assertJSONValueEqual(t, key, p.body[key], body[key])
			}
			if p.body["model"] != "upstream" || p.body["prompt"] != "cat" {
				t.Fatal("lost common fields")
			}
			for _, other := range []Vendor{Qwen, Seedream, Grok} {
				if other == v {
					continue
				}
				s.AdapterRevision = other.AdapterRevision()
				projected, err := other.project(s)
				if err != nil {
					t.Fatal(err)
				}
				projected.body = applyPassthrough(t, restored, other, projected.body)
				if _, ok := projected.body["future_nested"]; ok {
					t.Fatal("foreign options escaped into another protocol")
				}
			}
			after, _ := json.Marshal(restored)
			if string(frozen) != string(after) {
				t.Fatal("encoder mutated frozen IR")
			}
		})
	}
}

func TestSeedreamGroupCountFreezesAdmissionAndRestoresOptions(t *testing.T) {
	for _, options := range []string{`{}`, `{"max_images":3}`} {
		var body map[string]json.RawMessage
		_ = json.Unmarshal([]byte(`{"model":"public","prompt":"cat","sequential_image_generation":"auto","sequential_image_generation_options":`+options+`}`), &body)
		r, err := Seedream.DecodeRequest(body, nil)
		if err != nil {
			t.Fatal(err)
		}
		want := 15
		if strings.Contains(options, "3") {
			want = 3
		}
		if r.Output.Count != want || *r.ImageContract.Output.Count.Value != want {
			t.Fatal("group maximum not used for admission")
		}
		p, err := Seedream.project(provider.CapabilitySnapshot{Protocol: "CUSTOM", AdapterRevision: Seedream.AdapterRevision(), UpstreamModelID: "upstream", Request: r})
		if err != nil {
			t.Fatal(err)
		}
		if p.target.Output.Count.Mode != "at_most" || *p.target.Output.Count.Value != want {
			t.Fatal("lost group maximum")
		}
		if strings.Contains(strings.Join(p.warnings, " "), "output.count") {
			t.Fatal("restored group marked omitted")
		}
	}
	var invalid map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"model":"public","prompt":"cat","sequential_image_generation":"auto","sequential_image_generation_options":{"max_images":0}}`), &invalid)
	if _, err := Seedream.DecodeRequest(invalid, nil); err == nil {
		t.Fatal("zero count silently converted to default")
	}
}

func TestResultExtensionsStripProviderLocationsAndStayProtocolScoped(t *testing.T) {
	raw := []byte(`{"model":"upstream","created":123,"usage":{"images":1,"extra":"https://provider/private-nested"},"data":[{"url":"https://provider/private","b64_json":"secret","revised_prompt":"cat","future":false}]}`)
	ext, err := Seedream.decodeResultMetadata(raw)
	if err != nil {
		t.Fatal(err)
	}
	frozen, _ := json.Marshal(ext)
	if strings.Contains(string(frozen), "private") || strings.Contains(string(frozen), "secret") {
		t.Fatal("provider media retained in extension")
	}
	metadata, err := Seedream.ResultMetadata(ext, 1)
	if err != nil {
		t.Fatal(err)
	}
	if string(metadata.Data[0]["future"]) != "false" || len(metadata.Fields["usage"]) == 0 {
		t.Fatal("response fields lost")
	}
	foreign, err := Grok.ResultMetadata(ext, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign.Fields) != 0 || len(foreign.Data[0]) != 0 {
		t.Fatal("foreign response metadata restored")
	}
	if _, err := Seedream.ResultMetadata(ext, 2); err == nil {
		t.Fatal("wrong output count accepted")
	}
	cloned := media.CloneImageExtensions(ext)
	cloned[0].Value[0] = ' '
	after, _ := json.Marshal(ext)
	if !reflect.DeepEqual(frozen, after) {
		t.Fatal("extension clone aliases source")
	}
}
