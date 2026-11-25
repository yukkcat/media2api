package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseProcessingPolls(t *testing.T) {
	tests := []struct {
		name    string
		value   string
		want    int32
		wantErr bool
	}{
		{name: "default", value: "", want: defaultProcessingPolls},
		{name: "zero", value: "0", want: 0},
		{name: "bounded value", value: "10", want: 10},
		{name: "maximum", value: "1000", want: maxProcessingPolls},
		{name: "negative", value: "-1", wantErr: true},
		{name: "too large", value: "1001", wantErr: true},
		{name: "not an integer", value: "slow", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseProcessingPolls(test.value)
			if test.wantErr {
				if err == nil {
					t.Fatalf("parseProcessingPolls(%q) error = nil, want error", test.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseProcessingPolls(%q) error = %v", test.value, err)
			}
			if got != test.want {
				t.Fatalf("parseProcessingPolls(%q) = %d, want %d", test.value, got, test.want)
			}
		})
	}
}

func TestM2AJobPathSupportsPollAndCancel(t *testing.T) {
	state := &server{
		tasks:           map[string]*task{"fixture": {id: "fixture"}},
		byKey:           make(map[string]*task),
		processingPolls: 10,
	}
	handler := newHandler(state)

	request := httptest.NewRequest(http.MethodGet, "/v1/images/jobs/fixture", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("M2A poll status = %d, want 200", response.Code)
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Status != "processing" {
		t.Fatalf("M2A poll status body = %q, want processing", payload.Status)
	}

	request = httptest.NewRequest(http.MethodPost, "/v1/images/jobs/fixture/cancel", nil)
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK || state.cancel.Load() != 1 {
		t.Fatalf("M2A cancel status = %d, provider cancel count = %d", response.Code, state.cancel.Load())
	}
	if !state.tasks["fixture"].canceled.Load() {
		t.Fatal("M2A cancel did not mark the upstream task canceled")
	}
}

func TestGenerationOnlyReusesTaskForExplicitProviderKey(t *testing.T) {
	state := &server{tasks: make(map[string]*task), byKey: make(map[string]*task)}
	handler := newHandler(state)
	create := func(key string) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"prompt":"same image"}`))
		if key != "" {
			request.Header.Set("Idempotency-Key", key)
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != http.StatusAccepted {
			t.Fatalf("generation status = %d, want 202", response.Code)
		}
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		return payload.ID
	}

	first := create("")
	second := create("")
	if first == second {
		t.Fatalf("identical requests without a provider key reused task %q", first)
	}
	keyedFirst := create("provider-attempt-1")
	keyedRetry := create("provider-attempt-1")
	if keyedFirst != keyedRetry {
		t.Fatalf("retry with the same provider key returned %q then %q", keyedFirst, keyedRetry)
	}
	if state.submit.Load() != 3 {
		t.Fatalf("provider submissions = %d, want 3", state.submit.Load())
	}
}
