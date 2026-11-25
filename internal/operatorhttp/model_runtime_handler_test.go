package operatorhttp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type modelRuntimeReaderStub struct {
	counts   map[string]int
	captured time.Time
	err      error
	tenantID string
	modelIDs []string
}

func (stub *modelRuntimeReaderStub) ReadModelRuntimesByIDs(_ context.Context, tenantID string, modelIDs []string) (map[string]int, time.Time, error) {
	stub.tenantID = tenantID
	stub.modelIDs = append([]string(nil), modelIDs...)
	return stub.counts, stub.captured, stub.err
}

func TestGetModelRuntimesPreservesRequestedOrder(t *testing.T) {
	t.Parallel()

	first := "pm_01ARZ3NDEKTSV4RRFFQ69G5FB1"
	second := "pm_01ARZ3NDEKTSV4RRFFQ69G5FB2"
	captured := time.Date(2026, time.October, 24, 1, 2, 3, 0, time.UTC)
	reader := &modelRuntimeReaderStub{counts: map[string]int{first: 2, second: 7}, captured: captured}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?model_ids="+second+","+first, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	if !strings.Contains(body, `"model_id":"`+second+`"`) || !strings.Contains(body, `"model_id":"`+first+`"`) {
		t.Fatalf("body = %s", body)
	}
	if strings.Index(body, second) > strings.Index(body, first) {
		t.Fatalf("response did not preserve requested order: %s", body)
	}
	if reader.tenantID != testOperatorTenant || len(reader.modelIDs) != 2 || reader.modelIDs[0] != second || reader.modelIDs[1] != first {
		t.Fatalf("reader request = tenant %q models %v", reader.tenantID, reader.modelIDs)
	}
}

func TestGetModelRuntimesRejectsInvalidQuery(t *testing.T) {
	t.Parallel()

	reader := &modelRuntimeReaderStub{counts: map[string]int{}}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	for _, query := range []string{"", "model_ids=bad", "model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1,pm_01ARZ3NDEKTSV4RRFFQ69G5FB1"} {
		response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?"+query, nil)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("query %q status = %d, body = %s", query, response.Code, response.Body.String())
		}
	}
}

func TestGetModelRuntimesReportsUnavailableProjection(t *testing.T) {
	t.Parallel()

	reader := &modelRuntimeReaderStub{err: ErrChannelRuntimeUnavailable}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1", nil)
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "1" {
		t.Fatalf("status = %d, headers = %v, body = %s", response.Code, response.Header(), response.Body.String())
	}
}

func TestGetModelRuntimesReportsUnavailableCatalog(t *testing.T) {
	t.Parallel()

	reader := &modelRuntimeReaderStub{err: controlplane.ErrModelConfigUnavailable}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1", nil)
	if response.Code != http.StatusServiceUnavailable || response.Header().Get("Retry-After") != "1" {
		t.Fatalf("status = %d, headers = %v, body = %s", response.Code, response.Header(), response.Body.String())
	}
}

func TestGetModelRuntimesMapsMissingModelToNotFound(t *testing.T) {
	t.Parallel()

	reader := &modelRuntimeReaderStub{err: controlplane.ErrPublicModelNotFound}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1", nil)
	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"parent_not_found"`) {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestGetModelRuntimesRejectsIncompleteSnapshot(t *testing.T) {
	t.Parallel()

	reader := &modelRuntimeReaderStub{
		counts:   map[string]int{},
		captured: time.Date(2026, time.October, 24, 1, 2, 3, 0, time.UTC),
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1", nil)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}

func TestGetModelRuntimesMapsUnexpectedProjectionFailure(t *testing.T) {
	t.Parallel()

	reader := &modelRuntimeReaderStub{err: errors.New("redis unavailable")}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelRuntime: reader})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/models/runtime?model_ids=pm_01ARZ3NDEKTSV4RRFFQ69G5FB1", nil)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}
