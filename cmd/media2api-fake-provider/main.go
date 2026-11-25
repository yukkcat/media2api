// Command media2api-fake-provider is a deterministic OpenAI Images HTTP
// upstream used only by the local acceptance Compose profile. It is not a
// Provider Adapter and must never be registered in the production catalog.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var version = "dev"

const (
	processingPollsEnv     = "MEDIA2API_FAKE_PROVIDER_PROCESSING_POLLS"
	defaultProcessingPolls = int32(1)
	maxProcessingPolls     = int32(1000)
)

type task struct {
	id          string
	requestID   string
	pollCount   atomic.Int32
	canceled    atomic.Bool
	requestBody map[string]any
}

type server struct {
	mu              sync.Mutex
	sequence        atomic.Uint64
	tasks           map[string]*task
	byKey           map[string]*task
	processingPolls int32
	submit          atomic.Int64
	poll            atomic.Int64
	cancel          atomic.Int64
}

func main() {
	address := os.Getenv("MEDIA2API_FAKE_PROVIDER_ADDR")
	if strings.TrimSpace(address) == "" {
		address = ":8090"
	}
	if len(os.Args) > 1 && os.Args[1] == "--health" {
		response, err := http.Get("http://127.0.0.1:8090/health")
		if err != nil || response.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		_ = response.Body.Close()
		return
	}
	processingPolls, err := parseProcessingPolls(os.Getenv(processingPollsEnv))
	if err != nil {
		slog.Default().Error("invalid fake provider processing poll count", "env", processingPollsEnv, "error", err)
		os.Exit(2)
	}
	state := &server{tasks: make(map[string]*task), byKey: make(map[string]*task), processingPolls: processingPolls}
	server := &http.Server{Addr: address, Handler: newHandler(state), ReadHeaderTimeout: 5 * time.Second}
	slog.Default().Info("fake provider listening", "address", address, "version", version)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Default().Error("fake provider stopped", "error", err)
		os.Exit(1)
	}
}

func newHandler(state *server) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", state.health)
	mux.HandleFunc("/stats", state.stats)
	mux.HandleFunc("/v1/images/generations", state.generations)
	mux.HandleFunc("/v1/images/tasks/", state.operation)
	// M2A uses the platform job naming while the official OpenAI fixture keeps
	// its historical tasks path. Both paths resolve the same deterministic task
	// store so cancellation tests exercise the selected provider protocol.
	mux.HandleFunc("/v1/images/jobs/", state.operation)
	return mux
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "up"})
}

func (s *server) stats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	s.mu.Lock()
	tasks := make([]map[string]any, 0, len(s.tasks))
	for _, item := range s.tasks {
		tasks = append(tasks, map[string]any{"id": item.id, "polls": item.pollCount.Load()})
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"version": version, "submits": s.submit.Load(), "polls": s.poll.Load(), "cancels": s.cancel.Load(), "tasks": tasks,
	})
}

func (s *server) generations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "request body could not be read", "type": "invalid_request", "code": "invalid_request"}})
		return
	}
	var request map[string]any
	if err := json.Unmarshal(body, &request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]string{"message": "request body is not valid JSON", "type": "invalid_request", "code": "invalid_request"}})
		return
	}
	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	s.mu.Lock()
	var item *task
	if key != "" {
		item = s.byKey[key]
	}
	if item == nil {
		sequence := s.sequence.Add(1)
		item = &task{id: "fake-task-" + strconv.FormatUint(sequence, 10), requestID: "fake-request-" + strconv.FormatUint(sequence, 10), requestBody: request}
		if key != "" {
			s.byKey[key] = item
		}
		s.tasks[item.id] = item
		s.submit.Add(1)
	}
	s.mu.Unlock()
	w.Header().Set("X-Request-ID", item.requestID)
	status := "queued"
	if item.canceled.Load() {
		status = "cancelled"
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"id": item.id, "task_id": item.id, "status": status, "request_id": item.requestID})
}

func (s *server) operation(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/v1/images/tasks/")
	if id == r.URL.Path {
		id = strings.TrimPrefix(r.URL.Path, "/v1/images/jobs/")
	}
	id = strings.TrimSuffix(id, "/cancel")
	s.mu.Lock()
	item := s.tasks[id]
	s.mu.Unlock()
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]string{"message": "task not found", "type": "not_found", "code": "not_found"}})
		return
	}
	if strings.HasSuffix(r.URL.Path, "/cancel") || r.Method == http.MethodDelete {
		s.cancel.Add(1)
		item.canceled.Store(true)
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "task_id": id, "status": "cancelled"})
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	s.poll.Add(1)
	polls := item.pollCount.Add(1)
	if item.canceled.Load() {
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "task_id": id, "status": "cancelled"})
		return
	}
	if int32(polls) <= s.processingPolls {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "task_id": id, "status": "processing"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "task_id": id, "status": "completed", "request_id": item.requestID,
		"data": []map[string]string{{"b64_json": base64.StdEncoding.EncodeToString(onePixelPNG), "mime_type": "image/png", "revised_prompt": "fake acceptance image"}},
	})
}

func parseProcessingPolls(value string) (int32, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return defaultProcessingPolls, nil
	}
	parsed, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("must be an integer between 0 and %d", maxProcessingPolls)
	}
	if parsed < 0 || parsed > int64(maxProcessingPolls) {
		return 0, fmt.Errorf("must be between 0 and %d", maxProcessingPolls)
	}
	return int32(parsed), nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// A valid 1x1 transparent PNG. Keeping the output fixed makes the acceptance
// test deterministic while still exercising real artifact validation/storage.
var onePixelPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x60, 0x60, 0x60, 0x00,
	0x00, 0x00, 0x04, 0x00, 0x01, 0xf6, 0x17, 0x38, 0x55, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45,
	0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
}
