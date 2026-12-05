// Package media serves short-lived signed URLs for private media objects.
// It is intentionally separate from the authenticated client protocol routes:
// possession of the HMAC capability is the authorization for one object.
package media

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yukkcat/media2api/internal/artifact"
)

const Path = "/v1/media"

const signatureScheme = "media2api-local-v1"

// URLVerifier is implemented by local stores and the local fallback wrapper.
// The media endpoint never accepts a raw object key without this check.
type URLVerifier interface {
	VerifySignedURL(key string, expiresAt int64, signature string) bool
}

type Handler struct {
	store    artifact.ObjectStore
	verifier URLVerifier
	clock    func() time.Time
}

func NewHandler(store artifact.ObjectStore, verifier URLVerifier) (*Handler, error) {
	if store == nil || verifier == nil {
		return nil, errors.New("media Object Store and signed URL verifier are required")
	}
	return &Handler{store: store, verifier: verifier, clock: time.Now}, nil
}

func (handler *Handler) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if handler == nil || handler.store == nil || handler.verifier == nil {
		writeError(writer, http.StatusInternalServerError, "internal_error", "Media delivery is not configured")
		return
	}
	if request.URL.Path != Path {
		writeError(writer, http.StatusNotFound, "media_not_found", "Media object was not found")
		return
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		writer.Header().Set("Allow", http.MethodGet+", "+http.MethodHead)
		writeError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "Only GET and HEAD are supported")
		return
	}
	query := request.URL.Query()
	if query.Get("scheme") != signatureScheme {
		writeError(writer, http.StatusForbidden, "invalid_media_signature", "Media URL signature is invalid")
		return
	}
	key := query.Get("key")
	if err := artifact.ValidateObjectKey(key); err != nil {
		writeError(writer, http.StatusForbidden, "invalid_media_key", "Media URL key is invalid")
		return
	}
	expiresAt, err := strconv.ParseInt(query.Get("expires"), 10, 64)
	if err != nil || expiresAt <= 0 {
		writeError(writer, http.StatusForbidden, "invalid_media_signature", "Media URL signature is invalid")
		return
	}
	now := handler.now()
	if expiresAt <= now.Unix() {
		writeError(writer, http.StatusGone, "media_url_expired", "Media URL has expired")
		return
	}
	signature := query.Get("signature")
	if !validSignatureEncoding(signature) || !handler.verifier.VerifySignedURL(key, expiresAt, signature) {
		writeError(writer, http.StatusForbidden, "invalid_media_signature", "Media URL signature is invalid")
		return
	}
	reader, err := handler.store.Open(request.Context(), key)
	if err != nil {
		if errors.Is(err, artifact.ErrObjectNotFound) || errors.Is(err, os.ErrNotExist) || errors.Is(err, context.Canceled) {
			if errors.Is(err, context.Canceled) {
				return
			}
			writeError(writer, http.StatusNotFound, "media_not_found", "Media object was not found")
			return
		}
		writeError(writer, http.StatusServiceUnavailable, "media_unavailable", "Media storage is temporarily unavailable")
		return
	}
	defer func() { _ = reader.Close() }()

	// ObjectStore readers are deliberately only io.ReadCloser, so sniff a small
	// prefix and then stream the prefix plus the remaining body without loading
	// the image into memory.
	prefix, readErr := io.ReadAll(io.LimitReader(reader, 512))
	if readErr != nil {
		writeError(writer, http.StatusServiceUnavailable, "media_unavailable", "Media storage is temporarily unavailable")
		return
	}
	if len(prefix) == 0 {
		writeError(writer, http.StatusNotFound, "media_not_found", "Media object was empty")
		return
	}
	mediaType := contentType(key, prefix)
	remaining := expiresAt - now.Unix()
	if remaining < 1 {
		writeError(writer, http.StatusGone, "media_url_expired", "Media URL has expired")
		return
	}
	writer.Header().Set("Content-Type", mediaType)
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	if mediaType == artifact.SVGMediaType {
		writer.Header().Set("Content-Security-Policy", artifact.SVGContentSecurityPolicy)
	}
	writer.Header().Set("Cache-Control", fmt.Sprintf("private, max-age=%d", remaining))
	writer.Header().Set("Content-Disposition", "inline")
	if request.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(writer, io.MultiReader(bytes.NewReader(prefix), reader)); err != nil {
		// Headers may already be committed. The stream is still safe to abort;
		// the client will retry with the same capability while it is valid.
		return
	}
}

func (handler *Handler) now() time.Time {
	if handler.clock != nil {
		return handler.clock().UTC()
	}
	return time.Now().UTC()
}

func validSignatureEncoding(value string) bool {
	if len(value) != 43 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	if err == nil && len(decoded) == 32 {
		return true
	}
	// The local signer uses raw URL-safe Base64. Keep the check cheap and
	// leave exact authenticity to URLVerifier.
	for _, character := range value {
		switch {
		case character >= 'a' && character <= 'z', character >= 'A' && character <= 'Z',
			character >= '0' && character <= '9', character == '-', character == '_':
		default:
			return false
		}
	}
	return true
}

func contentType(key string, prefix []byte) string {
	if detected, err := artifact.DetectOutputImageMediaType(prefix); err == nil {
		return detected
	}
	if detected := http.DetectContentType(prefix); strings.HasPrefix(detected, "image/") {
		return detected
	}
	switch strings.ToLower(filepath.Ext(key)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return artifact.SVGMediaType
	default:
		return "application/octet-stream"
	}
}

func writeError(writer http.ResponseWriter, status int, code, message string) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(status)
	_, _ = io.WriteString(writer, `{"error":{"code":"`+code+`","message":"`+message+`"}}`)
}

var _ http.Handler = (*Handler)(nil)
