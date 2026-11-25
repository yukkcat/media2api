package artifactingress

import (
	"bytes"
	"context"

	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

// MaterializeInline publishes already-decoded, caller-bounded image bytes through
// the shared Ingress lifecycle. Callers own protocol identity, admission limits,
// and error rendering. Upload must run on replay too so changed bytes cannot
// silently reuse an existing Artifact.
func MaterializeInline(
	ctx context.Context,
	manager Manager,
	client intake.AuthenticatedClient,
	command CreateCommand,
	data []byte,
) (media.ArtifactReference, error) {
	if err := ctx.Err(); err != nil {
		return media.ArtifactReference{}, err
	}
	if manager == nil {
		return media.ArtifactReference{}, &Fault{
			Kind: FaultUnavailable, Code: "artifact_ingress_unavailable",
			Message: "Artifact Ingress is temporarily unavailable",
		}
	}
	if command.Encoding != EncodingRaw {
		return media.ArtifactReference{}, &Fault{
			Kind: FaultBadRequest, Code: "invalid_ingress_encoding",
			Message: "Decoded inline Input Artifacts require raw ingress encoding", Param: "encoding",
		}
	}
	created, err := manager.CreateSession(ctx, client, command)
	if err != nil {
		return media.ArtifactReference{}, err
	}
	completed, err := manager.Upload(ctx, client, UploadCommand{
		SessionID: created.Session.ID,
		Body:      bytes.NewReader(data),
	})
	if err != nil {
		return media.ArtifactReference{}, err
	}
	if completed.Status != StatusCompleted || completed.ArtifactID == "" {
		return media.ArtifactReference{}, ErrStateConflict
	}
	return media.ArtifactReference{ArtifactID: completed.ArtifactID, MediaType: command.MediaType}, nil
}
