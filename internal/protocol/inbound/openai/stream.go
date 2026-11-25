package openaiin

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
	"github.com/yukkcat/media2api/internal/provider"
)

type liveImageResponse struct {
	adapter     *Adapter
	ctx         context.Context
	principal   intake.AuthenticatedClient
	jobID       string
	operation   media.Operation
	reservation *nativebridge.Reservation
}

func (response liveImageResponse) VisitCreateImageResponse(w http.ResponseWriter) error {
	defer response.reservation.Release()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Media2API-Job-ID", response.jobID)
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	_ = controller.Flush()
	emit := func(event provider.StreamEvent) error {
		if event.Event != "" {
			if _, err := fmt.Fprintf(w, "event: %s\n", event.Event); err != nil {
				return err
			}
		}
		// Compact encoder output so a JSON string cannot inject an SSE field.
		var data bytes.Buffer
		if err := json.Compact(&data, event.Data); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data.Bytes()); err != nil {
			return err
		}
		return controller.Flush()
	}
	fail := func(code, message string) error {
		body, _ := json.Marshal(map[string]any{"type": "error", "error": openAIError(code, message, "server_error", "").Error})
		return emit(provider.StreamEvent{Event: "error", Data: body})
	}
	current, err := response.reservation.WaitStream(response.ctx, response.principal, clientProtocolIdentity(), response.jobID, func(event provider.StreamEvent) error {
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
			return err
		}
		if errors.Is(err, nativebridge.ErrTimeout) {
			return fail("sync_wait_timeout", "Native response wait timed out; the Job continues. Repeating this POST creates a new Job.")
		}
		if errors.Is(err, nativebridge.ErrCapacity) {
			return fail("sync_wait_capacity_exhausted", "Native response wait capacity is temporarily exhausted; the Job continues")
		}
		return fail("stream_unavailable", "Image stream is temporarily unavailable; the accepted Job continues.")
	}
	if current.Snapshot.Status != job.StatusSucceeded {
		if current.Error != nil {
			return fail(current.Error.Code, current.Error.Message)
		}
		return fail("media_execution_failed", "Image generation did not complete successfully")
	}
	artifacts, err := response.adapter.controller.ListArtifacts(response.reservation.ProjectionContext(response.ctx), response.principal, clientProtocolIdentity(), response.jobID, jobcontrol.ProjectionBase64)
	if err != nil {
		return fail("artifact_projection_unavailable", "Completed image projection is temporarily unavailable")
	}
	defer artifacts.Release()
	body, err := renderImages(current, artifacts.Artifacts, jobcontrol.ProjectionBase64)
	if err != nil {
		return fail("artifact_projection_unavailable", "Completed image projection is invalid")
	}
	kind := "image_generation.completed"
	if response.operation == media.OperationEdit {
		kind = "image_edit.completed"
	}
	var nativeEvents []map[string]json.RawMessage
	if current.Result != nil && current.Result.NativeResponse != nil && current.Result.NativeResponse.Protocol == "OPENAI" && current.Result.NativeResponse.Stream {
		if err := json.Unmarshal(current.Result.NativeResponse.Body, &nativeEvents); err != nil {
			return fail("artifact_projection_unavailable", "Completed image stream metadata is invalid")
		}
	}
	for index, item := range body.Data {
		if item.B64Json == nil {
			return fail("artifact_projection_unavailable", "Completed image bytes are unavailable")
		}
		event := map[string]any{"type": kind, "b64_json": base64.StdEncoding.EncodeToString(*item.B64Json), "created_at": body.Created}
		mergeImageEventMetadata(event, body.AdditionalProperties)
		mergeImageEventMetadata(event, item.AdditionalProperties)
		if index < len(nativeEvents) {
			mergeImageEventMetadata(event, nativeEvents[index])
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
			return err
		}
		if err := emit(provider.StreamEvent{Event: kind, Data: encoded}); err != nil {
			return err
		}
	}
	return nil
}

func mergeImageEventMetadata(event map[string]any, metadata map[string]json.RawMessage) {
	for key, value := range metadata {
		if key != "type" && key != "b64_json" && key != "url" {
			event[key] = value
		}
	}
}
