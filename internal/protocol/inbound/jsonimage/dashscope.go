package jsonimagein

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
)

func writeDashScopeTask(w http.ResponseWriter, id, status string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"output": map[string]string{"task_id": id, "task_status": status}})
}

func (a *adapter) queryDashScope(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, 405, "method_not_allowed", "Use GET")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, a.vendor.ClientPrefix()+"/tasks/")
	if id == "" || strings.ContainsAny(id, "/\\") {
		writeError(w, 404, "not_found", "Unknown image task")
		return
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, 401, "invalid_client_key", "Client Key is required")
		return
	}
	identity := Identity(a.vendor)
	current, err := a.controller.GetJob(r.Context(), principal, identity, id)
	if errors.Is(err, jobcontrol.ErrNotFound) {
		writeError(w, 404, "not_found", "Unknown image task")
		return
	}
	if err != nil {
		writeFailure(w, err)
		return
	}
	w.Header().Set("X-Media2API-Job-ID", id)
	switch current.Snapshot.Status {
	case job.StatusSucceeded:
		artifacts, err := a.controller.ListArtifacts(r.Context(), principal, identity, id, jobcontrol.ProjectionURL)
		if err != nil {
			writeFailure(w, err)
			return
		}
		defer artifacts.Release()
		response, err := Render(a.vendor, current, artifacts.Artifacts, jobcontrol.ProjectionURL)
		if err != nil {
			writeError(w, 503, "artifact_projection_unavailable", "Image result is unavailable")
			return
		}
		var output map[string]json.RawMessage
		_ = json.Unmarshal(response["output"], &output)
		output["task_id"], _ = json.Marshal(id)
		output["task_status"], _ = json.Marshal("SUCCEEDED")
		response["output"], _ = json.Marshal(output)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	case job.StatusCreated, job.StatusPreparingInputs, job.StatusQueued:
		writeDashScopeTask(w, id, "PENDING")
	case job.StatusFailed, job.StatusCanceled, job.StatusReviewRequired:
		status := "FAILED"
		if current.Snapshot.Status == job.StatusCanceled {
			status = "CANCELED"
		}
		if current.Snapshot.Status == job.StatusReviewRequired {
			status = "UNKNOWN"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"output": map[string]string{"task_id": id, "task_status": status, "code": "image_task_unavailable", "message": "Image task did not produce a deliverable result"}})
	default:
		writeDashScopeTask(w, id, "RUNNING")
	}
}
