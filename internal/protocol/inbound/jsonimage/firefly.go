package jsonimagein

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/artifactingress"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/protocol/inbound/clienthttp"
	codec "github.com/yukkcat/media2api/internal/provider/jsonimage"
)

func (a *adapter) uploadFirefly(w http.ResponseWriter, r *http.Request) bool {
	if a.vendor != codec.Firefly || r.URL.Path != a.vendor.ClientPrefix()+"/v2/storage/image" {
		return false
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "method_not_allowed", "Use POST")
		return true
	}
	principal, ok := clienthttp.Principal(r.Context())
	if !ok {
		writeError(w, 401, "invalid_client_key", "Client Key is required")
		return true
	}
	mt, err := artifact.CanonicalImageMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeError(w, 415, "invalid_content_type", "Use a supported image content type")
		return true
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, a.options.MaxArtifactBytes+1))
	if err != nil || len(data) == 0 || int64(len(data)) > a.options.MaxArtifactBytes {
		writeError(w, 413, "invalid_upload", "Image upload exceeds byte limit or is unreadable")
		return true
	}
	submissionID := clienthttp.NewSubmissionID("upload_")
	ref, err := artifactingress.MaterializeInline(r.Context(), a.options.InputIngress, principal, artifactingress.CreateCommand{IdempotencyScope: r.URL.Path, IdempotencyKey: submissionID, Encoding: artifactingress.EncodingRaw, MediaKind: media.KindImage, MediaType: mt}, data)
	if err != nil {
		writeFailure(w, err)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"images": []any{map[string]string{"id": ref.ArtifactID}}})
	return true
}

func (a *adapter) writeFireflyAccepted(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Content-Type", "application/json")
	// Relative links work behind proxies and never expose a supplier's task ID.
	_ = json.NewEncoder(w).Encode(map[string]any{"links": map[string]any{"result": map[string]string{"href": a.vendor.ClientPrefix() + "/v3/status/" + id}}, "progress": 0})
}

func fireflyStatus(status string) string {
	switch strings.ToUpper(status) {
	case "PROCESSING":
		return "running"
	case "FAIL":
		return "failed"
	default:
		return strings.ToLower(status)
	}
}
