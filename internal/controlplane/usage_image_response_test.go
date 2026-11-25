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
	if x.ResponseStatus == nil || *x.ResponseStatus != code || strings.Contains(x.RequestBody, "private-input") {
		t.Fatal("provider status changed or request URL exposed")
	}
	return x
}

func TestUsageFailedImageResponseResultFields(t *testing.T) {
	body := `{
		"data":[{"url":"https://i.imgur.com/data.png"}],
		"images":[{"url":"https://i.imgur.com/images.webp"}],
		"image_urls":["https://i.imgur.com/list.jpg"],
		"debug":{"data":[{"url":"https://i.imgur.com/hidden-debug.png"}]},
		"details":"download https://i.imgur.com/hidden-details.jpg",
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
	if len(got.Data) != 1 || got.Data[0].URL != "[redacted]" ||
		len(got.Images) != 1 || got.Images[0].URL != "[redacted]" ||
		len(got.ImageURLs) != 1 || got.ImageURLs[0] != "[redacted]" {
		t.Fatalf("redacted image fields = %+v, %+v, %+v", got.Data, got.Images, got.ImageURLs)
	}
	if strings.Contains(x.ResponseBody, "hidden-") || x.ResponseBodyState != "complete" ||
		got.Count.String() != "9007199254740993" || got.Status != "finished" {
		t.Fatal("secret exposed, capture state changed or ordinary response fields lost")
	}
}

func TestUsageFailedImageResponseRejectsIneligibleURLs(t *testing.T) {
	for _, raw := range []string{
		"https://i.imgur.com/hidden.jpg?sig=private",
		"https://i.imgur.com/hidden.jpg?[redacted]",
		"https://i.imgur.com/hidden.jpg#private",
		"https://name:private@i.imgur.com/hidden.jpg",
		"https://localhost/hidden.jpg", "https://192.168.5.4/hidden.jpg",
		"https://[::1]/hidden.jpg", "http://i.imgur.com/hidden.jpg",
		"https://i.imgur.com/sk-hidden-key.jpg",
		"https://i.imgur.com/hidden.jpg?", "https://i.imgur.com/hidden.jpg#",
		"https://i.imgur.com:9443/hidden.jpg", "https://printer.local/hidden.jpg",
		"https://i.imgur.com/%73k-hidden.png", "https://i.imgur.com/token/hidden.jpg",
	} {
		t.Run(raw, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"image_urls": []string{raw}})
			if err != nil {
				t.Fatal(err)
			}
			x := readUsageImageExchange(t, "FAILED", "complete", string(body))
			if !json.Valid([]byte(x.ResponseBody)) || strings.Contains(x.ResponseBody, "hidden") || strings.Contains(x.ResponseBody, "://") {
				t.Fatal("projected response exposed a URL or lost its JSON structure")
			}
		})
	}
}

func TestUsageFailedImageResponseProviderFormats(t *testing.T) {
	body := `{"data":{"image_urls":["https://cdn.example.com/a.png"]},"candidates":[{"content":{"parts":[
		{"fileData":{"mimeType":"image/png","fileUri":"https://cdn.example.com/b"}},
		{"file_data":{"mime_type":"image/jpeg","file_uri":"https://cdn.example.com/c"}},
		{"fileData":{"mimeType":"application/pdf","fileUri":"https://cdn.example.com/private"}},
		{"fileData":{"fileUri":"https://cdn.example.com/private"}}
	]}}],"callback":"https://cdn.example.com/a.png"}`
	x := readUsageImageExchange(t, "FAILED", "complete", body)
	if strings.Contains(x.ResponseBody, "://") || strings.Contains(x.ResponseBody, "cdn.example.com") ||
		strings.Contains(x.ResponseBody, "/a.png") || strings.Contains(x.ResponseBody, "/b") || strings.Contains(x.ResponseBody, "/c") ||
		strings.Contains(x.ResponseBody, "private") {
		t.Fatalf("projected nested image fields: %s", x.ResponseBody)
	}
}

func TestUsageImageResponseProjectionScope(t *testing.T) {
	const body = `{"data":[{"url":"https://i.imgur.com/private-result.png"}]}`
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
				t.Fatal("projected a URL outside a complete failed response or changed the successful response")
			}
			if tc.job == "FAILED" && (x.ResponseBody != "" || (x.ResponseBodyState != "invalid_json" && x.ResponseBodyState != "too_large")) {
				t.Fatalf("malformed or incomplete capture returned a body; state = %s", x.ResponseBodyState)
			}
		})
	}
}
