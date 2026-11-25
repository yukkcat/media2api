package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type channelRuntimeReaderStub struct {
	runtime  ChannelRuntime
	err      error
	runtimes map[string]ChannelRuntime
}

func (stub channelRuntimeReaderStub) ReadChannelRuntimes(_ context.Context, _ string, ids []string) (map[string]ChannelRuntime, error) {
	if stub.runtimes != nil {
		return stub.runtimes, stub.err
	}
	result := make(map[string]ChannelRuntime, len(ids))
	for _, id := range ids {
		result[id] = stub.runtime
	}
	return result, stub.err
}

func (stub channelRuntimeReaderStub) ReadChannelRuntime(context.Context, string, string) (ChannelRuntime, error) {
	return stub.runtime, stub.err
}

func TestGetChannelRuntime(t *testing.T) {
	t.Parallel()
	captured := time.Date(2026, time.September, 30, 1, 2, 3, 0, time.UTC)
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelRuntime: channelRuntimeReaderStub{
		runtime: ChannelRuntime{InFlight: 3, Limit: 32, Available: 29, CapturedAt: captured},
	}})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/chn_01ARZ3NDEKTSV4RRFFQ69G5FB2/runtime", nil)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"in_flight":3`) || !strings.Contains(response.Body.String(), `"available":29`) {
		t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestGetChannelRuntimeWithoutProjectionIsUnavailable(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/chn_01ARZ3NDEKTSV4RRFFQ69G5FB2/runtime", nil)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), `"code":"operator_unavailable"`) {
		t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestUnlimitedChannelRuntimeSingleAndBatch(t *testing.T) {
	for _, count := range []int{0, 1000} {
		handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelRuntime: channelRuntimeReaderStub{
			runtime: ChannelRuntime{InFlight: count, Limit: 0, Available: 0, CapturedAt: time.Now()},
		}})
		base := "/operator/v1/tenants/" + testOperatorTenant + "/channels"
		for _, path := range []string{base + "/chn_01ARZ3NDEKTSV4RRFFQ69G5FB2/runtime", base + "/runtime?channel_ids=chn_01ARZ3NDEKTSV4RRFFQ69G5FB2"} {
			response := performAuthorized(handler, http.MethodGet, path, nil)
			if response.Code != http.StatusOK {
				t.Fatalf("unlimited runtime count=%d: %d %s", count, response.Code, response.Body.String())
			}
		}
	}
}

func TestGetChannelRuntimesPreservesRequestedOrder(t *testing.T) {
	t.Parallel()
	first := "chn_01ARZ3NDEKTSV4RRFFQ69G5FB2"
	second := "chn_01ARZ3NDEKTSV4RRFFQ69G5FB3"
	captured := time.Now().UTC()
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelRuntime: channelRuntimeReaderStub{
		runtimes: map[string]ChannelRuntime{first: {InFlight: 0, Limit: 32, Available: 32, CapturedAt: captured}, second: {InFlight: 3, Limit: 8, Available: 5, CapturedAt: captured}},
	}})
	response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/runtime?channel_ids="+second+","+first, nil)
	var result struct {
		Data []struct {
			ChannelID string `json:"channel_id"`
			InFlight  int    `json:"in_flight"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || len(result.Data) != 2 || result.Data[0].ChannelID != second || result.Data[0].InFlight != 3 || result.Data[1].ChannelID != first || result.Data[1].InFlight != 0 {
		t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
	}
}

func TestGetChannelRuntimesRejectsInvalidQuery(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelRuntime: channelRuntimeReaderStub{}})
	for name, query := range map[string]string{"absent": "", "empty": "?channel_ids=", "invalid": "?channel_ids=bad", "duplicate": "?channel_ids=chn_01ARZ3NDEKTSV4RRFFQ69G5FB2,chn_01ARZ3NDEKTSV4RRFFQ69G5FB2", "oversized": "?channel_ids=" + strings.Repeat("chn_01ARZ3NDEKTSV4RRFFQ69G5FB2,", MaxChannelRuntimeBatch) + "chn_01ARZ3NDEKTSV4RRFFQ69G5FB2"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/runtime"+query, nil)
			if response.Code != http.StatusBadRequest {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestGetChannelRuntimesFailureStatus(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		reader ChannelRuntimeReader
		status int
	}{
		"unconfigured":        {nil, http.StatusServiceUnavailable},
		"not ready":           {channelRuntimeReaderStub{err: ErrChannelRuntimeUnavailable}, http.StatusServiceUnavailable},
		"timeout":             {channelRuntimeReaderStub{err: context.DeadlineExceeded}, http.StatusServiceUnavailable},
		"missing channel":     {channelRuntimeReaderStub{err: controlplane.ErrChannelNotFound}, http.StatusNotFound},
		"storage failure":     {channelRuntimeReaderStub{err: errors.New("database unavailable")}, http.StatusInternalServerError},
		"invalid snapshot":    {channelRuntimeReaderStub{runtime: ChannelRuntime{InFlight: -1, Limit: 32, Available: 32, CapturedAt: time.Now()}}, http.StatusInternalServerError},
		"incomplete snapshot": {channelRuntimeReaderStub{runtimes: map[string]ChannelRuntime{}}, http.StatusInternalServerError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelRuntime: test.reader})
			response := performAuthorized(handler, http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/runtime?channel_ids=chn_01ARZ3NDEKTSV4RRFFQ69G5FB2", nil)
			if response.Code != test.status {
				t.Fatalf("response = %d body = %s", response.Code, response.Body.String())
			}
			if test.status == http.StatusServiceUnavailable && response.Header().Get("Retry-After") != "1" {
				t.Fatalf("Retry-After = %q", response.Header().Get("Retry-After"))
			}
		})
	}
}
