package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/updatecheck"
)

type updateStatusStub struct {
	result updatecheck.Result
	force  bool
	calls  int
}

func (manager *updateStatusStub) Check(_ context.Context, force bool) updatecheck.Result {
	manager.force = force
	manager.calls++
	return manager.result
}

func TestSystemUpdateStatusUsesGeneratedContractAndForceParameter(t *testing.T) {
	t.Parallel()
	publishedAt := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC)
	manager := &updateStatusStub{result: updatecheck.Result{
		Current: "v1.0.0", Latest: "v1.1.0", UpdateAvailable: true,
		ReleaseURL:   "https://github.com/yukkcat/media2api/releases/tag/v1.1.0",
		ReleaseNotes: "Bug fixes", PublishedAt: publishedAt.Format(time.RFC3339),
		Status: "update_available",
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{SystemUpdateStatusManager: manager})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/system/update-status?force=true", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if !manager.force || manager.calls != 1 {
		t.Fatalf("manager force=%v calls=%d", manager.force, manager.calls)
	}
	var result map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["status"] != "UPDATE_AVAILABLE" || result["current_version"] != "v1.0.0" || result["latest_version"] != "v1.1.0" || result["published_at"] != publishedAt.Format(time.RFC3339) {
		t.Fatalf("response = %s", response.Body.String())
	}
	for _, removed := range []string{"checked_at", "message"} {
		if _, present := result[removed]; present {
			t.Fatalf("removed display field %q remains in response", removed)
		}
	}
}

func TestSystemUpdateStatusUnconfiguredAndCheckFailureAreSafe(t *testing.T) {
	t.Parallel()
	withoutManager := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(withoutManager, http.MethodGet, "/operator/v1/system/update-status", nil)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured status=%d body=%s", response.Code, response.Body.String())
	}

	manager := &updateStatusStub{result: updatecheck.Result{
		Current: "v1.0.0", ReleaseURL: updatecheck.DefaultReleaseURL,
		Status: "check_failed",
	}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{SystemUpdateStatusManager: manager})
	response = performAuthorized(handler, http.MethodGet, "/operator/v1/system/update-status", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"CHECK_FAILED"`) {
		t.Fatalf("check failure status=%d body=%s", response.Code, response.Body.String())
	}
}
