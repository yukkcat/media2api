package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	artifactapp "github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
)

func (repository *ArtifactRepository) StartTransfer(
	ctx context.Context,
	request artifactapp.TransitionRequest,
) (artifactapp.Snapshot, error) {
	if err := request.Validate(); err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("invalid Artifact transfer start: %w", err)
	}
	if err := request.Artifact.Status.ValidateTransition(artifactapp.ContentTransferring); err != nil {
		return artifactapp.Snapshot{}, err
	}
	jobID := request.Artifact.JobID
	return repository.transitionArtifact(ctx, request, "ARTIFACT_TRANSFERRING", emptyJSONObject, func(queries *postgresdb.Queries) (postgresdb.Artifact, error) {
		return queries.StartArtifactTransfer(ctx, postgresdb.StartArtifactTransferParams{
			UpdatedAt:       timestamptz(request.Now),
			TenantID:        request.Artifact.TenantID,
			ArtifactID:      request.Artifact.ID,
			JobID:           &jobID,
			ExpectedVersion: int64(request.Artifact.Version),
			ExpectedStatus:  string(request.Artifact.Status),
			AttemptID:       request.Artifact.AttemptID,
			Position:        int32(request.Artifact.Position),
		})
	})
}

func (repository *ArtifactRepository) MarkVerifying(
	ctx context.Context,
	request artifactapp.MarkVerifyingRequest,
) (artifactapp.Snapshot, error) {
	if err := request.Validate(); err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("invalid Artifact verifying transition: %w", err)
	}
	if err := request.Stored.Validate(); err != nil {
		return artifactapp.Snapshot{}, err
	}
	if request.Artifact.Status != artifactapp.ContentTransferring || request.Stored.Key != request.Artifact.ObjectKey {
		return artifactapp.Snapshot{}, artifactapp.ErrStateConflict
	}
	if err := request.Artifact.Status.ValidateTransition(artifactapp.ContentVerifying); err != nil {
		return artifactapp.Snapshot{}, err
	}
	payload, err := json.Marshal(artifactStoredEvent{
		SizeBytes:      request.Stored.SizeBytes,
		ChecksumSHA256: fmt.Sprintf("%x", request.Stored.ChecksumSHA256),
	})
	if err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("encode Artifact stored event: %w", err)
	}
	jobID := request.Artifact.JobID
	sizeBytes := request.Stored.SizeBytes
	return repository.transitionArtifact(ctx, request.TransitionRequest, "ARTIFACT_VERIFYING", payload, func(queries *postgresdb.Queries) (postgresdb.Artifact, error) {
		return queries.MarkArtifactVerifying(ctx, postgresdb.MarkArtifactVerifyingParams{
			SizeBytes:       &sizeBytes,
			ChecksumSha256:  request.Stored.ChecksumSHA256[:],
			UpdatedAt:       timestamptz(request.Now),
			TenantID:        request.Artifact.TenantID,
			ArtifactID:      request.Artifact.ID,
			JobID:           &jobID,
			ExpectedVersion: int64(request.Artifact.Version),
			AttemptID:       request.Artifact.AttemptID,
			Position:        int32(request.Artifact.Position),
		})
	})
}

func (repository *ArtifactRepository) MarkAvailable(
	ctx context.Context,
	request artifactapp.MarkAvailableRequest,
) (artifactapp.Snapshot, error) {
	if err := request.Validate(); err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("invalid Artifact available transition: %w", err)
	}
	if request.Artifact.Status != artifactapp.ContentVerifying {
		return artifactapp.Snapshot{}, artifactapp.ErrStateConflict
	}
	kind, err := mediaKindForVerifiedType(request.Metadata.MediaType)
	if err != nil {
		return artifactapp.Snapshot{}, err
	}
	if err := request.Metadata.Validate(kind); err != nil {
		return artifactapp.Snapshot{}, err
	}
	if int64(request.Metadata.Width) > int64(1<<31-1) || int64(request.Metadata.Height) > int64(1<<31-1) {
		return artifactapp.Snapshot{}, fmt.Errorf("verified media dimensions exceed PostgreSQL integer range")
	}
	if err := request.Artifact.Status.ValidateTransition(artifactapp.ContentAvailable); err != nil {
		return artifactapp.Snapshot{}, err
	}
	payload, err := json.Marshal(artifactAvailableEvent{
		MediaType:      request.Metadata.MediaType,
		Width:          request.Metadata.Width,
		Height:         request.Metadata.Height,
		DurationMillis: request.Metadata.DurationMillis,
		ExpiresAt:      request.ExpiresAt,
	})
	if err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("encode Artifact available event: %w", err)
	}
	jobID := request.Artifact.JobID
	mediaType := request.Metadata.MediaType
	width := nullablePositiveInt32(request.Metadata.Width)
	height := nullablePositiveInt32(request.Metadata.Height)
	duration := request.Metadata.DurationMillis
	return repository.transitionArtifact(ctx, request.TransitionRequest, "ARTIFACT_AVAILABLE", payload, func(queries *postgresdb.Queries) (postgresdb.Artifact, error) {
		return queries.MarkArtifactAvailable(ctx, postgresdb.MarkArtifactAvailableParams{
			MediaType:       &mediaType,
			Width:           width,
			Height:          height,
			DurationMillis:  &duration,
			ExpiresAt:       nullableTimestamptz(request.ExpiresAt),
			UpdatedAt:       timestamptz(request.Now),
			TenantID:        request.Artifact.TenantID,
			ArtifactID:      request.Artifact.ID,
			JobID:           &jobID,
			ExpectedVersion: int64(request.Artifact.Version),
			AttemptID:       request.Artifact.AttemptID,
			Position:        int32(request.Artifact.Position),
		})
	})
}

func (repository *ArtifactRepository) MarkFailed(
	ctx context.Context,
	request artifactapp.MarkFailedRequest,
) (artifactapp.Snapshot, error) {
	if err := request.Validate(); err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("invalid Artifact failed transition: %w", err)
	}
	if strings.TrimSpace(request.Code) == "" || strings.TrimSpace(request.Message) == "" {
		return artifactapp.Snapshot{}, fmt.Errorf("Artifact failure code and message are required")
	}
	if err := request.Artifact.Status.ValidateTransition(artifactapp.ContentFailed); err != nil {
		return artifactapp.Snapshot{}, err
	}
	payload, err := json.Marshal(artifactFailedEvent{Code: request.Code, Message: request.Message})
	if err != nil {
		return artifactapp.Snapshot{}, fmt.Errorf("encode Artifact failed event: %w", err)
	}
	jobID := request.Artifact.JobID
	return repository.transitionArtifact(ctx, request.TransitionRequest, "ARTIFACT_FAILED", payload, func(queries *postgresdb.Queries) (postgresdb.Artifact, error) {
		return queries.MarkArtifactFailed(ctx, postgresdb.MarkArtifactFailedParams{
			UpdatedAt:       timestamptz(request.Now),
			TenantID:        request.Artifact.TenantID,
			ArtifactID:      request.Artifact.ID,
			JobID:           &jobID,
			ExpectedVersion: int64(request.Artifact.Version),
			ExpectedStatus:  string(request.Artifact.Status),
			AttemptID:       request.Artifact.AttemptID,
			Position:        int32(request.Artifact.Position),
		})
	})
}

func mediaKindForVerifiedType(mediaType string) (media.Kind, error) {
	switch {
	case strings.HasPrefix(mediaType, "image/"):
		return media.KindImage, nil
	case strings.HasPrefix(mediaType, "video/"):
		return media.KindVideo, nil
	default:
		return "", fmt.Errorf("verified media type %q is unsupported", mediaType)
	}
}

func nullablePositiveInt32(value int) *int32 {
	if value == 0 {
		return nil
	}
	converted := int32(value)
	return &converted
}

type artifactStoredEvent struct {
	SizeBytes      int64  `json:"size_bytes"`
	ChecksumSHA256 string `json:"checksum_sha256"`
}

type artifactAvailableEvent struct {
	MediaType      string    `json:"media_type"`
	Width          int       `json:"width,omitempty"`
	Height         int       `json:"height,omitempty"`
	DurationMillis int64     `json:"duration_millis,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
}

type artifactFailedEvent struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
