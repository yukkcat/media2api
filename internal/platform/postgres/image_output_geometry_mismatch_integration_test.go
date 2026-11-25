package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/domain/job"
)

func TestImageOutputGeometryMismatchPreservesUpstreamOutput(t *testing.T) {
	f := newIntegrationFixture(t)
	var calls atomic.Int32
	png := base64.StdEncoding.EncodeToString(compositionSizedPNG(t, 2, 2))
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request struct{ Size string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Size != "1024x1024" {
			t.Errorf("upstream size=%q, err=%v", request.Size, err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": png}}})
	}))
	defer up.Close()
	key := seedOpenAICompositionRoute(t, f, up.URL+"/v1")
	handler, engine, resolver := newCompositionRuntime(t, f, key)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	done := make(chan compositionExecutionResult, 1)
	go func() { done <- executeCompositionJob(ctx, f, engine, resolver) }()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/jobs", strings.NewReader(`{"model":"image-pro","media_kind":"image","operation":"generate","input":{"prompt":"A paper boat"},"output":{"count":1,"width":1024,"height":1024,"delivery":"base64"}}`))
	req.Header.Set("Authorization", "Bearer "+f.clientToken)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	var submitted struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &submitted); err != nil || w.Code != http.StatusAccepted || submitted.ID == "" {
		t.Fatalf("submit HTTP %d: %s", w.Code, w.Body.String())
	}
	select {
	case run := <-done:
		if run.Err != nil || run.Final.JobStatus != job.StatusSucceeded {
			t.Fatalf("worker status=%s err=%v; HTTP %d %s", run.Final.JobStatus, run.Err, w.Code, w.Body.String())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	id, err := databaseID(submitted.ID, idPrefixJob)
	if err != nil {
		t.Fatal(err)
	}
	var succeeded bool
	if err := f.pool.QueryRow(ctx, `SELECT status='SUCCEEDED' AND next_action_at IS NULL FROM jobs WHERE id=$1 AND tenant_id=$2`, id, f.tenantID).Scan(&succeeded); err != nil || !succeeded || calls.Load() != 1 {
		t.Fatalf("completed without next action=%t upstream calls=%d err=%v", succeeded, calls.Load(), err)
	}
	var width, height int
	if err := f.pool.QueryRow(ctx, `SELECT width, height FROM artifacts WHERE tenant_id=$1 AND job_id=$2 AND kind='OUTPUT' AND content_status='AVAILABLE'`, f.tenantID, id).Scan(&width, &height); err != nil || width != 2 || height != 2 {
		t.Fatalf("stored upstream dimensions=%dx%d err=%v", width, height, err)
	}
}
