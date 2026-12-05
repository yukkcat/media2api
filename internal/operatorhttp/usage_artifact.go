package operatorhttp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactfetch"
	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
	"github.com/yukkcat/media2api/internal/media"
)

type ExternalUsageImageReader = artifactfetch.Reader

type verifiedUsageImage struct {
	reader    io.Reader
	cleanup   func() error
	release   func()
	size      int64
	mediaType string
	filename  string
	download  bool
}

type usageImageStaging struct {
	mu    sync.Mutex
	limit int64
	used  int64
}

func (staging *usageImageStaging) reserve(size int64) (func(), bool) {
	if !staging.take(size) {
		return nil, false
	}
	return func() { staging.give(size) }, true
}

func (staging *usageImageStaging) take(size int64) bool {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	if size < 1 || size > staging.limit-staging.used {
		return false
	}
	staging.used += size
	return true
}

func (staging *usageImageStaging) give(size int64) {
	staging.mu.Lock()
	defer staging.mu.Unlock()
	staging.used -= size
}

func (response verifiedUsageImage) VisitGetUsageArtifactContentResponse(w http.ResponseWriter) (err error) {
	defer response.release()
	if response.cleanup != nil {
		defer func() { err = errors.Join(err, response.cleanup()) }()
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if response.mediaType == artifact.SVGMediaType {
		w.Header().Set("Content-Security-Policy", artifact.SVGContentSecurityPolicy)
	}
	w.Header().Set("Content-Type", response.mediaType)
	w.Header().Set("Content-Length", fmt.Sprint(response.size))
	disposition := "inline"
	if response.download {
		disposition = "attachment"
	}
	w.Header().Set("Content-Disposition", disposition+`; filename="`+response.filename+`"`)
	w.WriteHeader(http.StatusOK)
	_, err = io.CopyN(w, response.reader, response.size)
	return err
}

func (adapter *Adapter) GetUsageArtifactContent(ctx context.Context, request generated.GetUsageArtifactContentRequestObject) (generated.GetUsageArtifactContentResponseObject, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if adapter.usageArtifacts == nil || adapter.usageArtifactMaxBytes < 1 || adapter.usageImageStaging == nil {
		return usageImageUnavailable(ctx), nil
	}
	badRequest := func() (generated.GetUsageArtifactContentResponseObject, error) {
		return generated.GetUsageArtifactContent400JSONResponse{BadRequestJSONResponse: generated.BadRequestJSONResponse(apiError(ctx, "invalid_request", "Invalid usage image identity"))}, nil
	}
	tenant, err := controlplane.DecodeID(string(request.TenantId), controlplane.IDTenant)
	if err != nil {
		return badRequest()
	}
	jobID, err := controlplane.DecodeID(request.JobId, controlplane.IDJob)
	if err != nil {
		return badRequest()
	}
	artifactID, err := controlplane.DecodeID(request.ArtifactId, controlplane.IDArtifact)
	if err != nil {
		return badRequest()
	}
	notFound := func() (generated.GetUsageArtifactContentResponseObject, error) {
		return generated.GetUsageArtifactContent404JSONResponse{NotFoundJSONResponse: generated.NotFoundJSONResponse(apiError(ctx, "not_found", "Usage image not found"))}, nil
	}
	internalFailure := func(stage string, err error) (generated.GetUsageArtifactContentResponseObject, error) {
		adapter.logger.Error("Operator usage image "+stage+" failed", "request_id", requestID(ctx), "error", err)
		return generated.GetUsageArtifactContent500JSONResponse{InternalErrorJSONResponse: generated.InternalErrorJSONResponse(apiError(ctx, "internal_error", "An unexpected control-plane failure occurred"))}, nil
	}
	object, err := adapter.usageArtifacts.FindUsageArtifact(ctx, tenant, jobID, artifactID)
	if errors.Is(err, controlplane.ErrUsageArtifactNotFound) {
		return notFound()
	}
	if err != nil {
		return internalFailure("lookup", err)
	}
	if object.ExternalURL != "" {
		return adapter.readExternalUsageImage(ctx, request, object.ExternalURL)
	}
	if adapter.usageArtifactStore == nil || adapter.usageArtifactStoreName == "" {
		return usageImageUnavailable(ctx), nil
	}
	mediaType, err := artifact.CanonicalOutputImageMediaType(object.MediaType)
	if err != nil || artifact.ValidateObjectKey(object.ObjectKey) != nil ||
		object.SizeBytes < 1 || object.SizeBytes > adapter.usageArtifactMaxBytes || object.SizeBytes > adapter.usageImageStaging.limit || object.ChecksumSHA256 == ([32]byte{}) {
		return notFound()
	}
	store, err := artifact.ResolveObjectStore(ctx, adapter.usageArtifactStore, adapter.usageArtifactStoreName, object.Store)
	if err != nil {
		return notFound()
	}
	release, ok := adapter.usageImageStaging.reserve(object.SizeBytes)
	if !ok {
		return usageImageAtCapacity(ctx), nil
	}
	verified := false
	defer func() {
		if !verified {
			release()
		}
	}()
	reader, err := store.Open(ctx, object.ObjectKey)
	if err != nil {
		if errors.Is(err, artifact.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist) {
			return notFound()
		}
		return internalFailure("open", err)
	}
	var closeOnce sync.Once
	var closeErr error
	closeReader := func() { closeOnce.Do(func() { closeErr = reader.Close() }) }
	stopClose := context.AfterFunc(ctx, closeReader)
	defer stopClose()
	defer closeReader()
	file, err := os.CreateTemp("", "media2api-usage-image-*")
	if err != nil {
		return internalFailure("staging", err)
	}
	defer func() {
		if !verified {
			_ = file.Close()
			_ = os.Remove(file.Name())
		}
	}()
	hash := sha256.New()
	count, readErr := io.CopyN(io.MultiWriter(file, hash), reader, object.SizeBytes)
	extraCount, extraErr := io.CopyN(io.Discard, reader, 1)
	closeReader()
	if ctx.Err() != nil {
		return internalFailure("read", ctx.Err())
	}
	if closeErr != nil {
		return internalFailure("close", closeErr)
	}
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return internalFailure("read", readErr)
	}
	if extraErr != nil && !errors.Is(extraErr, io.EOF) && !errors.Is(extraErr, io.ErrUnexpectedEOF) {
		return internalFailure("read", extraErr)
	}
	if count != object.SizeBytes || extraCount != 0 || !equalChecksum(hash.Sum(nil), object.ChecksumSHA256) {
		return notFound()
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return internalFailure("seek", err)
	}
	header := make([]byte, min(object.SizeBytes, 512))
	if _, err = io.ReadFull(file, header); err != nil {
		return internalFailure("staged read", err)
	}
	detected, err := artifact.DetectOutputImageMediaType(header)
	if err != nil || detected != mediaType {
		return notFound()
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return internalFailure("seek", err)
	}
	verified = true
	return usageImageResponse(request, mediaType, object.SizeBytes, file, release,
		func() error { return errors.Join(file.Close(), os.Remove(file.Name())) }), nil
}

func usageImageResponse(request generated.GetUsageArtifactContentRequestObject, mediaType string, size int64, reader io.Reader, release func(), cleanup func() error) verifiedUsageImage {
	extension := strings.TrimPrefix(mediaType, "image/")
	switch extension {
	case "jpeg":
		extension = "jpg"
	case "svg+xml":
		extension = "svg"
	}
	return verifiedUsageImage{reader: reader, cleanup: cleanup, release: release, size: size, mediaType: mediaType,
		filename: request.ArtifactId + "." + extension, download: request.Params.Download != nil && *request.Params.Download}
}

func usageImageUnavailable(ctx context.Context) generated.GetUsageArtifactContent503JSONResponse {
	return generated.GetUsageArtifactContent503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{Body: apiError(ctx, "usage_images_unavailable", "Usage images are temporarily unavailable")}}
}

func usageImageAtCapacity(ctx context.Context) generated.GetUsageArtifactContent503JSONResponse {
	retryAfter := 1
	return generated.GetUsageArtifactContent503JSONResponse{UnavailableJSONResponse: generated.UnavailableJSONResponse{
		Body:    apiError(ctx, "usage_images_at_capacity", "Usage images are temporarily at capacity"),
		Headers: generated.UnavailableResponseHeaders{RetryAfter: &retryAfter},
	}}
}

func (adapter *Adapter) readExternalUsageImage(ctx context.Context, request generated.GetUsageArtifactContentRequestObject, rawURL string) (generated.GetUsageArtifactContentResponseObject, error) {
	if adapter.usageExternalImages == nil || adapter.usageImageValidator == nil || !media.ValidDirectImageURL(rawURL) {
		return usageImageUnavailable(ctx), nil
	}
	remote, err := adapter.usageExternalImages.Open(ctx, rawURL)
	if err != nil || remote.Body == nil {
		return usageImageUnavailable(ctx), nil
	}
	defer func() { _ = remote.Body.Close() }()
	limit := adapter.usageArtifactMaxBytes
	if remote.ContentLength > limit || remote.ContentLength == 0 {
		return usageImageUnavailable(ctx), nil
	}
	if remote.ContentLength > 0 {
		limit = remote.ContentLength
	}
	// Reserve only the buffers actually needed, including for chunked
	// responses. Both the validation pass and the HTTP response reuse them.
	var blocks [][]byte
	var total, reserved int64
	release := func() { adapter.usageImageStaging.give(reserved) }
	verified := false
	defer func() {
		if !verified {
			release()
		}
	}()
	var first [1]byte
	for {
		_, err := io.ReadFull(remote.Body, first[:])
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || total == limit || ctx.Err() != nil {
			return usageImageUnavailable(ctx), nil
		}
		capacity := min(limit-total, 64<<10)
		if !adapter.usageImageStaging.take(capacity) {
			return usageImageAtCapacity(ctx), nil
		}
		reserved += capacity
		block := make([]byte, capacity)
		block[0] = first[0]
		n, err := io.ReadFull(remote.Body, block[1:])
		total += int64(n) + 1
		blocks = append(blocks, block[:n+1])
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return usageImageUnavailable(ctx), nil
		}
	}
	if total == 0 || remote.ContentLength >= 0 && total != remote.ContentLength {
		return usageImageUnavailable(ctx), nil
	}
	reader := func() io.Reader {
		parts := make([]io.Reader, len(blocks))
		for i, block := range blocks {
			parts[i] = bytes.NewReader(block)
		}
		return io.MultiReader(parts...)
	}
	meta, err := adapter.usageImageValidator.Validate(ctx, media.KindImage, remote.MediaType, reader(), total)
	if err != nil || ctx.Err() != nil {
		return usageImageUnavailable(ctx), nil
	}
	verified = true
	return usageImageResponse(request, meta.MediaType, total, reader(), release, nil), nil
}

func equalChecksum(actual []byte, expected [32]byte) bool {
	if len(actual) != len(expected) {
		return false
	}
	var diff byte
	for index, value := range actual {
		diff |= value ^ expected[index]
	}
	return diff == 0
}
