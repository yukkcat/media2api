package jsonimagein

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func writeJimeng(w http.ResponseWriter, code int, message string, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": message, "data": data})
}

func (a *adapter) queryJimeng(w http.ResponseWriter, r *http.Request, principal intake.AuthenticatedClient, body map[string]json.RawMessage) {
	var id, model string
	if json.Unmarshal(body["task_id"], &id) != nil || id == "" || json.Unmarshal(body["req_key"], &model) != nil || model == "" {
		writeError(w, 400, "invalid_request", "task_id and req_key are required")
		return
	}
	projection := jobcontrol.ProjectionBase64
	if raw, ok := body["req_json"]; ok {
		var encoded string
		var options map[string]json.RawMessage
		if json.Unmarshal(raw, &encoded) != nil || json.Unmarshal([]byte(encoded), &options) != nil || options == nil {
			writeError(w, 400, "invalid_request", "req_json must be a JSON object encoded as a string")
			return
		}
		var omitted []string
		for key, value := range options {
			if key == "return_url" {
				var enabled bool
				if json.Unmarshal(value, &enabled) != nil {
					writeError(w, 400, "invalid_request", "return_url must be boolean")
					return
				}
				if enabled {
					projection = jobcontrol.ProjectionURL
				}
			} else {
				omitted = append(omitted, "req_json."+key)
			}
		}
		if len(omitted) > 0 {
			sort.Strings(omitted)
			w.Header().Set("X-Media2API-Omitted-Fields", strings.Join(omitted, ", "))
		}
	}
	identity := Identity(codec.Jimeng)
	current, err := a.controller.GetJob(r.Context(), principal, identity, id)
	if errors.Is(err, jobcontrol.ErrNotFound) {
		writeJimeng(w, 10000, "Success", map[string]any{"status": "not_found"})
		return
	}
	if err != nil {
		writeFailure(w, err)
		return
	}
	if current.Snapshot.CanonicalRequest.PublicModelID != model {
		writeJimeng(w, 10000, "Success", map[string]any{"status": "not_found"})
		return
	}
	w.Header().Set("X-Media2API-Job-ID", id)
	switch current.Snapshot.Status {
	case job.StatusSucceeded:
		artifacts, err := a.controller.ListArtifacts(r.Context(), principal, identity, id, projection)
		if err != nil {
			writeFailure(w, err)
			return
		}
		defer artifacts.Release()
		response, err := Render(codec.Jimeng, current, artifacts.Artifacts, projection)
		if err != nil {
			writeError(w, 503, "artifact_projection_unavailable", "Image result is unavailable")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	case job.StatusFailed, job.StatusCanceled:
		writeJimeng(w, 50000, "Image task failed", map[string]any{"status": "done"})
	case job.StatusReviewRequired:
		writeJimeng(w, 50000, "Image task requires reconciliation", nil)
	case job.StatusCreated, job.StatusPreparingInputs, job.StatusQueued:
		writeJimeng(w, 10000, "Success", map[string]any{"status": "in_queue"})
	default:
		writeJimeng(w, 10000, "Success", map[string]any{"status": "generating"})
	}
}
