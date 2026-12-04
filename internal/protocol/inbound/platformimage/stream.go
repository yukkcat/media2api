package platformimage

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/nativebridge"
	openaiin "github.com/yukkcat/media2api/internal/protocol/inbound/openai"
	"github.com/yukkcat/media2api/internal/provider"
)

func (h *Handler) stream(w http.ResponseWriter, r *http.Request, principal intake.AuthenticatedClient, jobID string, operation media.Operation, reservation *nativebridge.Reservation) {
	defer reservation.Release()
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Media2API-Job-ID", jobID)
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	_ = controller.Flush()

	emit := func(event provider.StreamEvent) error {
		if event.Event != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", event.Event); err != nil {
				return err
			}
		}
		var data bytes.Buffer
		if err := json.Compact(&data, event.Data); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data.Bytes()); err != nil {
			return err
		}
		return controller.Flush()
	}
	fail := func(code, message string) {
		body, _ := json.Marshal(map[string]any{
			"type":  "error",
			"error": map[string]any{"code": code, "message": message, "type": "server_error"},
		})
		_ = emit(provider.StreamEvent{Event: "error", Data: body})
	}

	current, err := reservation.WaitStream(ctx, principal, identity(), jobID, func(event provider.StreamEvent) error {
		var envelope struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(event.Data, &envelope) != nil {
			return nil
		}
		if envelope.Type != "image_generation.partial_image" && envelope.Type != "image_edit.partial_image" {
			return nil
		}
		event.Event = envelope.Type
		return emit(event)
	})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}
		if errors.Is(err, nativebridge.ErrTimeout) {
			fail("sync_wait_timeout", "Native response wait timed out; the Job continues. Repeating this POST creates a new Job.")
			return
		}
		if errors.Is(err, nativebridge.ErrCapacity) {
			fail("sync_wait_capacity_exhausted", "Native response wait capacity is temporarily exhausted; the Job continues")
			return
		}
		fail("stream_unavailable", "Image stream is temporarily unavailable; the accepted Job continues.")
		return
	}
	if current.Snapshot.Status != job.StatusSucceeded {
		if current.Error != nil {
			fail(current.Error.Code, current.Error.Message)
			return
		}
		fail("media_execution_failed", "Image generation did not complete successfully")
		return
	}
	artifacts, err := h.controller.ListArtifacts(reservation.ProjectionContext(ctx), principal, identity(), jobID, jobcontrol.ProjectionBase64)
	if err != nil {
		fail("artifact_projection_unavailable", "Completed image projection is temporarily unavailable")
		return
	}
	defer artifacts.Release()
	body, err := openaiin.RenderImageResult(current, artifacts.Artifacts, jobcontrol.ProjectionBase64)
	if err != nil {
		fail("artifact_projection_unavailable", "Completed image projection is invalid")
		return
	}
	kind := "image_generation.completed"
	if operation == media.OperationEdit {
		kind = "image_edit.completed"
	}
	var nativeEvents []map[string]json.RawMessage
	if current.Result != nil && current.Result.NativeResponse != nil && current.Result.NativeResponse.Protocol == "OPENAI" && current.Result.NativeResponse.Stream {
		if err := json.Unmarshal(current.Result.NativeResponse.Body, &nativeEvents); err != nil {
			fail("artifact_projection_unavailable", "Completed image stream metadata is invalid")
			return
		}
	}
	for index, item := range body.Data {
		if item.B64Json == nil {
			fail("artifact_projection_unavailable", "Completed image bytes are unavailable")
			return
		}
		event := map[string]any{
			"type":       kind,
			"b64_json":   base64.StdEncoding.EncodeToString(*item.B64Json),
			"created_at": body.Created,
			"model":      current.Snapshot.CanonicalRequest.PublicModelID,
		}
		mergeStreamMetadata(event, body.AdditionalProperties)
		mergeStreamMetadata(event, item.AdditionalProperties)
		if index < len(nativeEvents) {
			mergeStreamMetadata(event, nativeEvents[index])
		}
		if body.Background != nil {
			event["background"] = *body.Background
		}
		if body.OutputFormat != nil {
			event["output_format"] = *body.OutputFormat
		}
		if body.Quality != nil {
			event["quality"] = *body.Quality
		}
		if body.Size != nil {
			event["size"] = *body.Size
		}
		if body.Usage != nil {
			event["usage"] = body.Usage
		}
		encoded, err := json.Marshal(event)
		if err != nil {
			return
		}
		if err := emit(provider.StreamEvent{Event: kind, Data: encoded}); err != nil {
			return
		}
	}
}

func mergeStreamMetadata(event map[string]any, metadata map[string]json.RawMessage) {
	for key, value := range metadata {
		if key != "type" && key != "b64_json" && key != "url" {
			event[key] = value
		}
	}
}
