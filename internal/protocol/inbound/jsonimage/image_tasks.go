package jsonimagein

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func (a *adapter) writeImageTask(w http.ResponseWriter, r *http.Request, id, status string) {
	w.Header().Set("Content-Type", "application/json")
	if a.vendor == codec.Flux {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		pollingURL := url.URL{Scheme: scheme, Host: r.Host, Path: a.vendor.ClientPrefix() + "/get_result", RawQuery: "id=" + url.QueryEscape(id)}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "status": status, "polling_url": pollingURL.String()})
	} else {
		_ = json.NewEncoder(w).Encode(map[string]any{"Response": map[string]string{"JobId": id, "JobStatusCode": status}})
	}
}

func (a *adapter) queryFlux(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeError(w, 405, "method_not_allowed", "Use GET")
		return
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, 401, "invalid_client_key", "Client Key is required")
		return
	}
	if len(r.URL.Query()["id"]) != 1 {
		writeError(w, 400, "invalid_task_id", "Use one task id")
		return
	}
	a.queryImageTask(w, r, principal, r.URL.Query().Get("id"), "")
}

func (a *adapter) queryImageTask(w http.ResponseWriter, r *http.Request, principal intake.AuthenticatedClient, id, model string) {
	if id == "" {
		writeError(w, 400, "invalid_task_id", "Task ID is required")
		return
	}
	identity := Identity(a.vendor)
	current, err := a.controller.GetJob(r.Context(), principal, identity, id)
	if errors.Is(err, jobcontrol.ErrNotFound) || err == nil && model != "" && current.Snapshot.CanonicalRequest.PublicModelID != model {
		writeError(w, 404, "not_found", "Unknown image task")
		return
	}
	if err != nil {
		writeFailure(w, err)
		return
	}
	w.Header().Set("X-Media2API-Job-ID", id)
	if current.Snapshot.Status == job.StatusSucceeded {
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
		if a.vendor == codec.Flux {
			response["id"], _ = json.Marshal(id)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
		return
	}
	status := "Pending"
	switch current.Snapshot.Status {
	case job.StatusFailed, job.StatusCanceled:
		status = "Error"
	case job.StatusReviewRequired:
		status = "Task not found"
	}
	if a.vendor == codec.Hunyuan {
		switch status {
		case "Pending":
			status = "2"
		case "Error":
			status = "4"
		default:
			writeError(w, 503, "image_task_unavailable", "Image task requires reconciliation")
			return
		}
	}
	a.writeImageTask(w, r, id, status)
}
