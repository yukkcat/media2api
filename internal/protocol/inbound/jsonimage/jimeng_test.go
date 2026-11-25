package jsonimagein

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/previewassets"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func jimengPath(action string) string {
	return codec.Jimeng.ClientPrefix() + "/?Action=" + action + "&Version=" + codec.JimengVersion
}

func TestJimengClientAsyncSubmissionAndStoredResult(t *testing.T) {
	store := &inlineStore{}
	h, f := imageHandler(t, codec.Jimeng, []string{codec.Jimeng.Protocol()}, Options{InputIngress: store})
	raw, _ := json.Marshal(map[string]any{"req_key": "public", "prompt": "cat", "force_single": true, "image_urls": []string{"data:image/png;base64," + previewassets.Samples()[0].Base64}})
	r := perform(h, jimengPath(codec.JimengSubmitAction), string(raw))
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"task_id":"job-image"`) || f.calls != 1 || f.releases != 0 || store.uploads != 1 {
		t.Fatalf("submit did not return immediately: %d %s", r.Code, r.Body.String())
	}
	if f.command.ClientProtocol != Identity(codec.Jimeng) || f.command.CanonicalRequest.ImageContract == nil || f.command.CanonicalRequest.NativeRequest != nil || f.command.CanonicalRequest.Inputs[0].ArtifactID != "art-input" {
		t.Fatal("bypassed shared intake and IR")
	}
	// Even a malformed result extension cannot replace verified artifacts or expose task IDs.
	f.current.Result.ImageContract.Extensions = []media.ImageExtension{{Namespace: codec.Jimeng.ResultNamespace(), Version: codec.Version, Value: json.RawMessage(`{"fields":{"jimeng_data":{"status":"done","task_id":"private-task","image_urls":["https://private"],"binary_data_base64":["private"],"future":false}},"data":[{}]}`)}}
	for _, url := range []bool{false, true} {
		query := `{"req_key":"public","task_id":"job-image"}`
		if url {
			query = `{"req_key":"public","task_id":"job-image","req_json":"{\"return_url\":true,\"logo_info\":{}}"}`
		}
		r = perform(h, jimengPath(codec.JimengPollAction), query)
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"status":"done"`) || strings.Contains(r.Body.String(), "private") {
			t.Fatalf("query: %s", r.Body.String())
		}
		if url {
			if !strings.Contains(r.Body.String(), "https://host.example/art-output") || r.Header().Get("X-Media2API-Omitted-Fields") != "req_json.logo_info" {
				t.Fatal("URL result or omission missing")
			}
		} else if !strings.Contains(r.Body.String(), `"binary_data_base64":["AQID"]`) {
			t.Fatal("missing verified base64")
		}
	}
	if f.calls != 1 || f.releases != 2 {
		t.Fatal("query generated another task or retained artifact lease")
	}
}

func TestJimengClientStatusAndProtocolRestrictions(t *testing.T) {
	h, f := imageHandler(t, codec.Jimeng, []string{codec.Jimeng.Protocol()}, Options{})
	for status, want := range map[job.Status]string{job.StatusCreated: "in_queue", job.StatusQueued: "in_queue", job.StatusSucceeded: "done", job.StatusFailed: "done", job.StatusReviewRequired: "Image task requires reconciliation"} {
		f.current.Snapshot.Status = status
		r := perform(h, jimengPath(codec.JimengPollAction), `{"req_key":"public","task_id":"job-image"}`)
		if !strings.Contains(r.Body.String(), want) || f.calls != 0 {
			t.Fatalf("status %s: %s", status, r.Body.String())
		}
	}
	r := perform(h, jimengPath(codec.JimengPollAction), `{"req_key":"another-model","task_id":"job-image"}`)
	if !strings.Contains(r.Body.String(), `"status":"not_found"`) {
		t.Fatal("model isolation lost")
	}
	for _, path := range []string{codec.Jimeng.ClientPrefix() + "/", jimengPath("CVGetResult"), jimengPath(codec.JimengSubmitAction) + "&Action=duplicate"} {
		if r := perform(h, path, `{"req_key":"public","prompt":"cat"}`); r.Code != 400 || f.calls != 0 {
			t.Fatal("unknown/ambiguous action accepted")
		}
	}
	h, f = imageHandler(t, codec.Jimeng, []string{"OPENAI"}, Options{})
	for _, action := range []string{codec.JimengSubmitAction, codec.JimengPollAction} {
		if r := perform(h, jimengPath(action), "not JSON"); r.Code != 403 || f.calls != 0 {
			t.Fatal("key protocol restriction bypassed")
		}
	}
}
