package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/media"
)

// StreamEvent is a complete provider SSE event. Progress is transient; the
// durable Completion remains the authority for the final successful result.
type StreamEvent struct {
	Event string          `json:"event,omitempty"`
	Data  json.RawMessage `json:"data"`
}

type ProgressSink interface {
	Publish(context.Context, ExecutionSnapshot, StreamEvent) error
}

type ProgressEvent struct {
	Cursor string
	Event  StreamEvent
}

// ProgressReader is called only after Job Control has verified tenant, client
// key and frozen client-protocol ownership of the Job.
type ProgressReader interface {
	ReadProgress(context.Context, string, string, string) ([]ProgressEvent, error)
}

// TransientOutputDescriptor carries a URL or inline image only across the
// live synchronous response path. It must not be written to progress streams,
// Job documents, Artifact manifests, logs, or databases.
type TransientOutputDescriptor struct {
	Position  int    `json:"position"`
	ID        string `json:"id"`
	MediaType string `json:"media_type"`
	URL       string `json:"url,omitempty"`
	Base64    string `json:"base64,omitempty"`
}

func (output TransientOutputDescriptor) Validate() error {
	if output.Position < 0 {
		return fmt.Errorf("transient output position is invalid")
	}
	if _, err := ulid.ParseStrict(output.ID); err != nil {
		return fmt.Errorf("transient output ID is invalid")
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(output.MediaType)), "image/") {
		return fmt.Errorf("transient output media type is invalid")
	}
	if (output.URL == "") == (output.Base64 == "") {
		return fmt.Errorf("transient output requires exactly one image source")
	}
	if output.URL != "" && !media.ValidDirectImageURL(output.URL) {
		return fmt.Errorf("transient output URL is invalid")
	}
	if output.Base64 != "" {
		count, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding.Strict(), strings.NewReader(output.Base64)))
		if err != nil || count == 0 {
			return fmt.Errorf("transient output Base64 is invalid")
		}
	}
	return nil
}

// TransientOutputEvent scopes an ephemeral output to the Job that produced it.
type TransientOutputEvent struct {
	TenantID string                    `json:"tenant_id"`
	JobID    string                    `json:"job_id"`
	Output   TransientOutputDescriptor `json:"output"`
}

type TransientOutputPublisher interface {
	PublishTransientOutput(context.Context, ExecutionSnapshot, TransientOutputDescriptor) error
}

type TransientOutputSubscription interface {
	Events() <-chan TransientOutputEvent
	Close() error
}

type TransientOutputSubscriber interface {
	SubscribeTransientOutputs(context.Context, string, string) (TransientOutputSubscription, error)
}
