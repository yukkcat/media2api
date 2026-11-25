package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRunLoadTestCreatesIndependentRequestsAndBoundsConcurrency(t *testing.T) {
	var active atomic.Int32
	var maximum atomic.Int32
	var mu sync.Mutex
	keys := make([]string, 0, 24)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			previous := maximum.Load()
			if current <= previous || maximum.CompareAndSwap(previous, current) {
				break
			}
		}
		mu.Lock()
		keys = append(keys, request.Header.Get("Idempotency-Key"))
		mu.Unlock()
		time.Sleep(2 * time.Millisecond)
		writer.WriteHeader(http.StatusAccepted)
		_, _ = writer.Write([]byte(`{"id":"job_test","status":"queued"}`))
	}))
	defer server.Close()

	config := loadtestConfig{
		URL:             server.URL,
		Method:          http.MethodPost,
		Requests:        24,
		Concurrency:     4,
		Timeout:         time.Second,
		ContentType:     "application/json",
		MaxResponseBody: 1024,
		Headers:         make(http.Header),
	}
	summary := runLoadTest(context.Background(), config, []byte(`{"prompt":"test"}`))
	if summary.Completed != 24 || summary.Succeeded != 24 || summary.Failed != 0 {
		t.Fatalf("summary = %+v", summary)
	}
	if maximum.Load() > 4 {
		t.Fatalf("maximum active requests = %d, want <= 4", maximum.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 24 {
		t.Fatalf("received keys = %d", len(keys))
	}
	for _, key := range keys {
		if key != "" {
			t.Fatalf("unexpected client idempotency key = %q", key)
		}
	}
}

func TestRunLoadTestFailureAccounting(t *testing.T) {
	var unexpectedKeys atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Idempotency-Key") != "" {
			unexpectedKeys.Add(1)
		}
		if request.Header.Get("X-Expected") != "yes" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		writer.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	config := loadtestConfig{
		URL:             server.URL,
		Method:          http.MethodPost,
		Requests:        12,
		Concurrency:     3,
		Timeout:         time.Second,
		ContentType:     "application/json",
		MaxResponseBody: 1024,
		Headers:         http.Header{"X-Expected": []string{"yes"}},
	}
	summary := runLoadTest(context.Background(), config, nil)
	if summary.Completed != 12 || summary.Succeeded != 12 || summary.Failed != 0 {
		t.Fatalf("summary = %+v", summary)
	}
	if unexpectedKeys.Load() != 0 {
		t.Fatalf("unexpected client idempotency keys = %d", unexpectedKeys.Load())
	}
}

func TestWriteReportJSON(t *testing.T) {
	config := loadtestConfig{Report: "json"}
	summary := loadtestSummary{
		Planned:      1,
		Completed:    1,
		Succeeded:    1,
		StatusCounts: map[int]int{http.StatusOK: 1},
		Latencies:    []time.Duration{10 * time.Millisecond},
		Elapsed:      20 * time.Millisecond,
	}
	var output json.RawMessage
	buffer := &jsonBuffer{value: &output}
	if err := writeReport(buffer, config, summary); err != nil {
		t.Fatalf("writeReport() error = %v", err)
	}
	var document reportDocument
	if err := json.Unmarshal(output, &document); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if document.SucceededRequests != 1 || document.StatusCounts["200"] != 1 {
		t.Fatalf("document = %+v", document)
	}
}

type jsonBuffer struct {
	value *json.RawMessage
}

func (buffer *jsonBuffer) Write(payload []byte) (int, error) {
	*buffer.value = append((*buffer.value)[:0], payload...)
	return len(payload), nil
}
