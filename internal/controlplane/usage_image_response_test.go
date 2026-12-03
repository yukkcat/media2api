package controlplane

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func readUsageImageExchange(t *testing.T, status, captureState, body string) UsageProviderHTTPExchange {
	t.Helper()
	row := usageTestRow(testNextResourceULID)
	row.Status = status
	code := 200 // The provider can return images even when the job fails later.
	repo := &usageRepositoryStub{detail: UsageLogDetailRecord{
		UsageLogRecord: row,
		ProviderExchanges: []UsageProviderHTTPExchange{{
			AttemptID: testFirstResourceULID, Operation: "submit", ResponseStatus: &code,
			ResponseContentType: "application/json", ResponseBodyState: captureState, ResponseBody: body,
			RequestBodyState: "complete", RequestBody: `{"image_urls":["https://i.imgur.com/private-input.png"]}`,
		}},
	}}
	catalog, err := NewCatalog(repo)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := catalog.GetUsageLog(context.Background(), UsageLogDetailRequest{
		TenantID: "ten_" + testTenantULID, JobID: "job_" + testNextResourceULID,
	})
	if err != nil || len(detail.ProviderExchanges) != 1 {
		t.Fatalf("provider exchanges = %d, err = %v", len(detail.ProviderExchanges), err)
	}
	x := detail.ProviderExchanges[0]
	if x.ResponseStatus == nil || *x.ResponseStatus != code || !strings.Contains(x.RequestBody, "https://i.imgur.com/private-input.png") {
		t.Fatal("provider status changed or request URL lost")
	}
	return x
}

func TestUsageFailedImageResponseResultFields(t *testing.T) {
	body := `{
		"data":[{"url":"https://i.imgur.com/data.png"}],
		"images":[{"url":"https://i.imgur.com/images.webp"}],
		"image_urls":["https://i.imgur.com/list.jpg"],
		"debug":{"data":[{"url":"https://i.imgur.com/debug.png?signature=hidden-sig"}]},
		"details":"download https://i.imgur.com/details.jpg?token=hidden-token",
		"api_key":"hidden-key",
		"note":"sk-hidden-secret",
		"b64":"data:image/png;base64,hidden-inline",
		"count":9007199254740993,
		"status":"finished"
	}`
	x := readUsageImageExchange(t, "FAILED", "complete", body)
	type imageRef struct{ URL string }
	var got struct {
		Data, Images []imageRef
		ImageURLs    []string `json:"image_urls"`
		Count        json.Number
		Status       string
	}
	if err := json.Unmarshal([]byte(x.ResponseBody), &got); err != nil {
		t.Fatalf("invalid projected JSON: %v", err)
	}
	if len(got.Data) != 1 || got.Data[0].URL != "https://i.imgur.com/data.png" ||
		len(got.Images) != 1 || got.Images[0].URL != "https://i.imgur.com/images.webp" ||
		len(got.ImageURLs) != 1 || got.ImageURLs[0] != "https://i.imgur.com/list.jpg" {
		t.Fatalf("projected image fields = %+v, %+v, %+v", got.Data, got.Images, got.ImageURLs)
	}
	if strings.Contains(x.ResponseBody, "hidden-") || x.ResponseBodyState != "complete" ||
		got.Count.String() != "9007199254740993" || got.Status != "finished" {
		t.Fatal("secret exposed, capture state changed or ordinary response fields lost")
	}
}

func TestUsageFailedImageResponseSanitizesSecretsInURLs(t *testing.T) {
	for _, raw := range []string{
		"https://i.imgur.com/file.jpg?sig=hidden-sig",
		"https://i.imgur.com/file.jpg?[redacted]",
		"https://i.imgur.com/file.jpg#hidden-frag",
		"https://name:hidden-pass@i.imgur.com/file.jpg",
		"https://i.imgur.com/sk-hidden-key.jpg",
		"https://i.imgur.com/%73k-hidden.png",
	} {
		t.Run(raw, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"image_urls": []string{raw}})
			if err != nil {
				t.Fatal(err)
			}
			x := readUsageImageExchange(t, "FAILED", "complete", string(body))
			if !json.Valid([]byte(x.ResponseBody)) || strings.Contains(x.ResponseBody, "hidden") {
				t.Fatalf("projected response exposed secret or lost JSON structure: %s", x.ResponseBody)
			}
		})
	}
}

func TestUsageFailedImageResponseProviderFormats(t *testing.T) {
	body := `{"data":{"image_urls":["https://cdn.example.com/a.png"]},"candidates":[{"content":{"parts":[
		{"fileData":{"mimeType":"image/png","fileUri":"https://cdn.example.com/b"}},
		{"file_data":{"mime_type":"image/jpeg","file_uri":"https://cdn.example.com/c"}}
	]}}],"callback":"https://cdn.example.com/a.png?signature=private"}`
	x := readUsageImageExchange(t, "FAILED", "complete", body)
	for _, want := range []string{"https://cdn.example.com/a.png", "https://cdn.example.com/b", "https://cdn.example.com/c", "signature=[redacted]"} {
		if !strings.Contains(x.ResponseBody, want) {
			t.Fatalf("projected response missing %q: %s", want, x.ResponseBody)
		}
	}
	if strings.Contains(x.ResponseBody, "signature=private") {
		t.Fatalf("projected response exposed signature: %s", x.ResponseBody)
	}
}

func TestUsageImageResponseProjectionScope(t *testing.T) {
	const body = `{"data":[{"url":"https://i.imgur.com/result.png?token=private-result"}]}`
	for _, tc := range []struct{ name, job, state, body string }{
		{"success", "SUCCEEDED", "complete", body},
		{"running", "RUNNING", "complete", body},
		{"incomplete", "FAILED", "too_large", body},
		{"malformed", "FAILED", "complete", strings.TrimSuffix(body, "}")},
		{"trailing JSON", "FAILED", "complete", body + "{}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := readUsageImageExchange(t, tc.job, tc.state, tc.body)
			if strings.Contains(x.ResponseBody, "private-result") || (tc.job == "SUCCEEDED" && x.ResponseBody != safeUsageText(body, 16384)) {
				t.Fatal("exposed a secret token or changed the successful response")
			}
			if tc.job == "FAILED" && (x.ResponseBody != "" || (x.ResponseBodyState != "invalid_json" && x.ResponseBodyState != "too_large")) {
				t.Fatalf("malformed or incomplete capture returned a body; state = %s", x.ResponseBodyState)
			}
		})
	}
}
