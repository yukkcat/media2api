package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/selfupdate"
	"github.com/yukkcat/media2api/internal/updatecheck"
)

type updateStatusStub struct {
	result updatecheck.Result
	force  bool
	calls  int
}

type updateTaskStub struct {
	state  selfupdate.State
	err    error
	target string
	calls  int
}

func (stub *updateTaskStub) Status() selfupdate.State { return stub.state }
func (stub *updateTaskStub) Start(target string) (selfupdate.State, error) {
	stub.calls++
	stub.target = target
	return stub.state, stub.err
}

func TestSystemUpdateTaskAuthorizationAndContract(t *testing.T) {
	t.Parallel()
	stub := &updateTaskStub{state: selfupdate.State{Supported: true, Phase: "CHECKING", CurrentVersion: "v1.0.0", TargetVersion: "v1.1.0", UpdatedAt: time.Now().UTC()}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{SystemUpdateManager: stub})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/system/update", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"phase":"CHECKING"`) {
		t.Fatalf("read status: %d %s", response.Code, response.Body)
	}
	response = performAuthorized(handler, http.MethodPost, "/operator/v1/system/update", strings.NewReader(`{"target_version":"v1.1.0"}`))
	if response.Code != http.StatusAccepted || stub.target != "v1.1.0" || stub.calls != 1 {
		t.Fatalf("start: %d %s calls=%d target=%s", response.Code, response.Body, stub.calls, stub.target)
	}
	request := httptest.NewRequest(http.MethodPost, "/operator/v1/system/update", strings.NewReader(`{"target_version":"v1.1.0"}`))
	request.Header.Set("Content-Type", "application/json")
	unauthorized := httptest.NewRecorder()
	handler.ServeHTTP(unauthorized, request)
	if unauthorized.Code != http.StatusUnauthorized || stub.calls != 1 {
		t.Fatalf("unauthorized start: status=%d calls=%d", unauthorized.Code, stub.calls)
	}
}

func TestSystemUpdateTaskRejectsInvalidBodiesAndMapsFailures(t *testing.T) {
	t.Parallel()
	stub := &updateTaskStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{SystemUpdateManager: stub})
	for _, body := range []string{`{}`, `{"target_version":""}`, `{"target_version":"v1.1.0","url":"https://example.com/evil"}`} {
		response := performAuthorized(handler, http.MethodPost, "/operator/v1/system/update", strings.NewReader(body))
		if response.Code != http.StatusBadRequest || stub.calls != 0 {
			t.Fatalf("invalid body %s: status=%d calls=%d", body, response.Code, stub.calls)
		}
	}
	for _, test := range []struct {
		err    error
		status int
	}{{selfupdate.ErrBusy, 409}, {selfupdate.ErrInvalidTarget, 400}, {selfupdate.ErrUnsupported, 503}, {selfupdate.ErrStateUnavailable, 503}} {
		stub.err = test.err
		response := performAuthorized(handler, http.MethodPost, "/operator/v1/system/update", strings.NewReader(`{"target_version":"v1.1.0"}`))
		if response.Code != test.status {
			t.Fatalf("error %v: %d %s", test.err, response.Code, response.Body)
		}
	}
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
		CurrentPublishedAt: time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC).Format(time.RFC3339),
		Status:             "update_available",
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
	if result["status"] != "UPDATE_AVAILABLE" || result["current_version"] != "v1.0.0" || result["latest_version"] != "v1.1.0" || result["published_at"] != publishedAt.Format(time.RFC3339) || result["current_published_at"] != "2026-10-01T08:00:00Z" {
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
