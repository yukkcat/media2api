package jsonimagein

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func (a *adapter) writeCurrentTask(w http.ResponseWriter, id, status string) {
	w.Header().Set("Content-Type", "application/json")
	if a.vendor == codec.Firefly {
		_ = json.NewEncoder(w).Encode(map[string]string{"jobId": id, "status": fireflyStatus(status)})
		return
	}
	body := map[string]string{"id": id}
	if a.vendor == codec.Zhipu {
		body["task_status"], body["request_id"] = status, id
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (a *adapter) currentTaskQuery(w http.ResponseWriter, r *http.Request) bool {
	var prefix string
	if a.vendor == codec.Firefly {
		prefix = a.vendor.ClientPrefix() + "/v3/status/"
	}
	if a.vendor == codec.Zhipu {
		prefix = a.vendor.ClientPrefix() + "/async-result/"
	}
	if a.vendor == codec.Stability {
		for _, path := range []string{"/results/", "/stable-image/upscale/creative/result/"} {
			if strings.HasPrefix(r.URL.Path, a.vendor.ClientPrefix()+path) {
				prefix = a.vendor.ClientPrefix() + path
			}
		}
	}
	if prefix == "" || !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, 405, "method_not_allowed", "Use GET")
		return true
	}
	id := strings.TrimPrefix(r.URL.Path, prefix)
	if id == "" || strings.ContainsAny(id, "/\\") {
		writeError(w, 404, "not_found", "Unknown image task")
		return true
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, 401, "invalid_client_key", "Client Key is required")
		return true
	}
	identity := Identity(a.vendor)
	current, err := a.controller.GetJob(r.Context(), principal, identity, id)
	if errors.Is(err, jobcontrol.ErrNotFound) {
		writeError(w, 404, "not_found", "Unknown image task")
		return true
	}
	if err != nil {
		writeFailure(w, err)
		return true
	}
	w.Header().Set("X-Media2API-Job-ID", id)
	switch current.Snapshot.Status {
	case job.StatusSucceeded:
		projection := jobcontrol.ProjectionURL
		if a.vendor == codec.Stability {
			projection = jobcontrol.ProjectionBase64
		}
		artifacts, err := a.controller.ListArtifacts(r.Context(), principal, identity, id, projection)
		if err != nil {
			writeFailure(w, err)
			return true
		}
		defer artifacts.Release()
		response, err := Render(a.vendor, current, artifacts.Artifacts, projection)
		if err != nil {
			writeError(w, 503, "artifact_projection_unavailable", "Image result is unavailable")
			return true
		}
		if a.vendor == codec.Firefly {
			result, _ := json.Marshal(response)
			response = map[string]json.RawMessage{"result": result}
			response["jobId"], _ = json.Marshal(id)
			response["status"], _ = json.Marshal("succeeded")
		}
		if a.vendor == codec.Zhipu {
			response["image_result"] = response["data"]
			delete(response, "data")
			delete(response, "created")
			response["task_status"], _ = json.Marshal("SUCCESS")
			response["model"], _ = json.Marshal(current.Snapshot.CanonicalRequest.PublicModelID)
			response["request_id"], _ = json.Marshal(id)
		}
		if a.vendor == codec.Stability && !strings.Contains(r.Header.Get("Accept"), "application/json") {
			if len(artifacts.Artifacts) != 1 {
				writeError(w, 503, "artifact_projection_unavailable", "One image is required")
				return true
			}
			output := artifacts.Artifacts[0]
			if len(output.Bytes) == 0 {
				writeError(w, 503, "artifact_projection_unavailable", "Image bytes are unavailable")
				return true
			}
			w.Header().Set("Content-Type", output.MediaType)
			w.Header().Set("finish-reason", "SUCCESS")
			_, _ = w.Write(output.Bytes)
			return true
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	case job.StatusReviewRequired:
		writeError(w, 503, "image_task_unavailable", "Image task requires reconciliation")
	case job.StatusFailed, job.StatusCanceled:
		if a.vendor == codec.Zhipu || a.vendor == codec.Firefly {
			a.writeCurrentTask(w, id, "FAIL")
		} else {
			writeError(w, 502, "image_generation_failed", "Image task failed")
		}
	default:
		if a.vendor == codec.Stability {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
		}
		a.writeCurrentTask(w, id, "PROCESSING")
	}
	return true
}
