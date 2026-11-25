package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/yukkcat/media2api/internal/clientkey"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/egress"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	redisplatform "github.com/yukkcat/media2api/internal/platform/redis"
	"github.com/yukkcat/media2api/internal/provider/secrets"
	"github.com/yukkcat/media2api/internal/scheduling"
)

// Explicit opt-in: this test launches one production all-role Application,
// accepting 1000 distinct HTTP jobs at once. A barrier in the HTTP upstream
// proves simultaneous remote operations, not just 1000 serial completions.
func TestSingleWorkerThousandImageBurst(t *testing.T) {
	if os.Getenv("MEDIA2API_TEST_BURST") != "1" {
		t.Skip("set MEDIA2API_TEST_BURST=1 for the full-chain capacity gate")
	}
	dbURL, redisURL := os.Getenv("MEDIA2API_TEST_DATABASE_URL"), os.Getenv("MEDIA2API_TEST_REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Fatal("real test PostgreSQL and Redis URLs are required")
	}
	const count = 1000
	const imageSide = 1024
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	schema := "media2api_burst_" + strings.ToLower(ulid.Make().String())
	base, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if _, err = base.Exec(ctx, "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if _, err := base.Exec(clean, "DROP SCHEMA "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	u, err := url.Parse(dbURL)
	if err != nil || u.Scheme == "" {
		t.Fatal("test database URL must be a PostgreSQL URI")
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	isolatedURL := u.String()
	if err := postgresplatform.InitializeSchema(ctx, isolatedURL, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, isolatedURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	// A separate, empty logical database also isolates provider-health keys.
	// Never FLUSHDB: cleanup deletes only the exact keys made in this test DB.
	ru, err := url.Parse(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	ru.Path = "/15"
	opts, err := goredis.ParseURL(ru.String())
	if err != nil {
		t.Fatal(err)
	}
	rc := goredis.NewClient(opts)
	defer func() { _ = rc.Close() }()
	size, err := rc.DBSize(ctx).Result()
	if err != nil || size != 0 {
		t.Fatalf("burst requires an empty Redis DB 15; size=%d err=%v", size, err)
	}
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		var cursor uint64
		var created []string
		for {
			keys, next, err := rc.Scan(clean, cursor, "m2a:*", 1000).Result()
			if err != nil {
				t.Error(err)
				return
			}
			created = append(created, keys...)
			cursor = next
			if cursor == 0 {
				break
			}
		}
		if len(created) > 0 {
			if err := rc.Del(clean, created...).Err(); err != nil {
				t.Error(err)
			}
		}
	}()
	store, err := redisplatform.NewProjectionStore(rc)
	if err != nil {
		t.Fatal(err)
	}
	domain := "m2a:{burst-" + strings.ToLower(ulid.Make().String()) + ":000}"
	pepper, master := bytes.Repeat([]byte{0x4b}, 32), bytes.Repeat([]byte{0x61}, 32)
	key, err := clientkey.Generate(pepper)
	if err != nil {
		t.Fatal(err)
	}
	tenant, client, model, revision, channel, credential := ulid.Make().String(), ulid.Make().String(), ulid.Make().String(), ulid.Make().String(), ulid.Make().String(), ulid.Make().String()
	var pngBuffer bytes.Buffer
	if err := png.Encode(&pngBuffer, image.NewNRGBA(image.Rect(0, 0, imageSide, imageSide))); err != nil {
		t.Fatal(err)
	}
	imageBytes := pngBuffer.Bytes()
	encodedImage := base64.StdEncoding.EncodeToString(imageBytes)
	gate, reached := make(chan struct{}), make(chan struct{})
	var release sync.Once
	defer release.Do(func() { close(gate) })
	var active, peak, submits atomic.Int64
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/images/generations" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		submits.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		if n == count {
			close(reached)
		}
		select {
		case <-gate:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{{"b64_json": encodedImage}}})
	}))
	defer func() { release.Do(func() { close(gate) }); upstream.Close() }()
	envelope, err := secrets.Seal(master, "v1", []byte(`{"api_key":"mock-only"}`), []byte(tenant+"\x00"+channel+"\x00"+credential))
	if err != nil {
		t.Fatal(err)
	}
	seed := &pgx.Batch{}
	seed.Queue(`INSERT INTO tenants(id,name) VALUES($1,'Burst test')`, tenant)
	seed.Queue(`INSERT INTO client_keys (id, tenant_id, key_prefix, secret_hash) VALUES ($1, $2, $3, $4)`, client, tenant, key.KeyPrefix, key.SecretHash[:])
	seed.Queue(`INSERT INTO public_models(id,tenant_id,public_id) VALUES($1,$2,'burst-image')`, model, tenant)
	seed.Queue(`INSERT INTO model_revisions(id,tenant_id,public_model_id,revision,scheduling_domain_id,capabilities,partial_output_policy) VALUES($1,$2,$3,1,$4,$5,'REQUIRE_ALL')`, revision, tenant, model, domain, `{"media_kind":"image","operations":["generate"],"max_outputs":1,"max_width":2048,"max_height":2048,"allowed_qualities":["standard"]}`)
	seed.Queue(`UPDATE public_models SET active_revision_id=$1 WHERE id=$2`, revision, model)
	seed.Queue(`INSERT INTO client_key_model_grants(tenant_id,client_key_id,public_model_id) VALUES($1,$2,$3)`, tenant, client, model)
	seed.Queue(`INSERT INTO channels(id,tenant_id,name,protocol,base_url,adapter_revision,max_remote_operations) VALUES($1,$2,'Burst mock','OPENAI',$3,'openai-images-v1',0)`, channel, tenant, upstream.URL+"/v1")
	seed.Queue(`INSERT INTO provider_credentials (id, tenant_id, channel_id, name, secret_envelope, key_version) VALUES ($1, $2, $3, 'Channel key', $4, 'v1')`, credential, tenant, channel, envelope)
	seed.Queue(`INSERT INTO model_revision_routes (tenant_id, model_revision_id, channel_id, route_priority, route_weight, upstream_model_id, adapter_revision) VALUES ($1, $2, $3, 0, 1, 'gpt-image-1', 'openai-images-v1')`, tenant, revision, channel)
	if err := pool.SendBatch(ctx, seed).Close(); err != nil {
		t.Fatal(err)
	}
	config, err := LoadConfig(nil, func(key string) (string, bool) {
		if key == envOperatorToken {
			return "0123456789abcdef0123456789abcdef", true
		}
		return "", false
	})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	config.HTTPAddress = listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	config.DatabaseURL, config.RedisURL, config.SchedulerDomain = isolatedURL, ru.String(), domain
	config.ClientKeyPepper, config.ProviderMasterKey = pepper, master
	config.ObjectStoreDriver, config.ObjectStoreRoot = "local", t.TempDir()
	logFile, err := os.CreateTemp(t.TempDir(), "burst-*.log")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logFile.Close() }()
	application := New(config, slog.New(slog.NewJSONHandler(logFile, nil)), "burst-test")
	// The only upstream is this test's loopback server. Host proxies must not affect its concurrency.
	application.egressFactory = egress.NewFactory(egress.Selector{Direct: true})
	runContext, stop := context.WithCancel(ctx)
	ended := make(chan error, 1)
	go func() { ended <- application.Run(runContext) }()
	defer func() {
		stop()
		select {
		case err := <-ended:
			if err != nil {
				t.Errorf("application shutdown: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Error("application did not stop")
		}
		if t.Failed() {
			if data, err := os.ReadFile(logFile.Name()); err == nil {
				if len(data) > 12000 {
					data = data[len(data)-12000:]
				}
				t.Log(string(data))
			}
		}
	}()
	transport := &http.Transport{MaxIdleConns: 2000, MaxIdleConnsPerHost: 2000}
	httpClient := &http.Client{Transport: transport, Timeout: 4 * time.Minute}
	defer transport.CloseIdleConnections()
	endpoint := "http://" + config.HTTPAddress
	for {
		resp, err := httpClient.Get(endpoint + "/health/ready")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		select {
		case err := <-ended:
			ended <- err
			t.Fatalf("application startup: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	// Establish the sockets before releasing the HTTP request barrier. This
	// measures 1000 concurrent jobs independently of the OS TCP accept backlog.
	// No request is retried, and every upstream call must overlap at the gate.
	transport.CloseIdleConnections()
	connections := make(chan net.Conn, count)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	for range count {
		connection, err := dialer.DialContext(ctx, "tcp", config.HTTPAddress)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = connection.Close() }()
		connections <- connection
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		select {
		case connection := <-connections:
			return connection, nil
		default:
			return dialer.DialContext(ctx, network, address)
		}
	}
	start := time.Now()
	barrier := make(chan struct{})
	var wg sync.WaitGroup
	type submission struct {
		id      string
		elapsed time.Duration
		err     error
	}
	results := make(chan submission, count)
	for i := range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-barrier
			body := fmt.Sprintf(`{"model":"burst-image","media_kind":"image","operation":"generate","input":{"prompt":"image %d"},"output":{"count":1,"width":%d,"height":%d,"quality":"standard","delivery":"artifact"}}`, i, imageSide, imageSide)
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v1/jobs", strings.NewReader(body))
			if err != nil {
				results <- submission{err: err}
				return
			}
			req.Header.Set("Authorization", "Bearer "+key.Token)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", fmt.Sprintf("burst-image-%04d", i))
			resp, err := httpClient.Do(req)
			if err != nil {
				results <- submission{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				results <- submission{err: fmt.Errorf("read submit %d: %w", i, err)}
				return
			}
			if resp.StatusCode != http.StatusAccepted {
				results <- submission{err: fmt.Errorf("submit %d status=%d body=%s", i, resp.StatusCode, data)}
				return
			}
			var created struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(data, &created); err != nil {
				results <- submission{err: fmt.Errorf("decode accepted job: %w", err)}
				return
			}
			if created.ID == "" {
				results <- submission{err: fmt.Errorf("accepted job has no ID")}
				return
			}
			results <- submission{id: created.ID, elapsed: time.Since(start)}
		}()
	}
	close(barrier)
	wg.Wait()
	close(results)
	ids := make(map[string]bool, count)
	latencies := make([]time.Duration, 0, count)
	failedSubmissions := 0
	for result := range results {
		if result.err != nil {
			failedSubmissions++
			if failedSubmissions <= 5 {
				t.Log(result.err)
			}
		} else {
			ids[result.id] = true
			latencies = append(latencies, result.elapsed)
		}
	}
	if failedSubmissions > 0 || len(ids) != count {
		select {
		case err := <-ended:
			ended <- err
			t.Logf("application exited during submissions: %v", err)
		default:
			resp, err := httpClient.Get(endpoint + "/health/live")
			if err == nil {
				_ = resp.Body.Close()
				t.Logf("application still live after submissions: HTTP %d", resp.StatusCode)
			} else {
				t.Logf("application liveness after submissions: %v", err)
			}
		}
		t.Fatalf("accepted unique jobs=%d, failed=%d, want %d", len(ids), failedSubmissions, count)
	}
	select {
	case <-reached:
	case <-ctx.Done():
		t.Fatalf("upstream peak=%d submits=%d: %v", peak.Load(), submits.Load(), ctx.Err())
	}
	atPeak := time.Since(start)
	permits, _, err := store.ReadPermitCount(ctx, domain, scheduling.PermitScopeChannel, channel)
	if err != nil || permits != count {
		t.Fatalf("live channel permits=%d want=%d err=%v", permits, count, err)
	}
	var heap runtime.MemStats
	runtime.ReadMemStats(&heap)
	operator, err := postgresplatform.NewOperatorRepository(pool)
	if err != nil {
		t.Fatal(err)
	}
	usageStart := time.Now()
	usage, err := operator.ListUsageLogs(ctx, controlplane.UsageLogQuery{ListQuery: controlplane.ListQuery{TenantID: tenant, Limit: 100}})
	if err != nil || len(usage) != 100 {
		t.Fatalf("usage read under load rows=%d err=%v", len(usage), err)
	}
	usageLatency := time.Since(usageStart)
	release.Do(func() { close(gate) })
	var succeeded, failed int
	for {
		if err := pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='SUCCEEDED'),count(*) FILTER (WHERE terminal_at IS NOT NULL AND status<>'SUCCEEDED') FROM jobs`).Scan(&succeeded, &failed); err != nil {
			t.Fatal(err)
		}
		if failed > 0 {
			t.Fatalf("terminal failures=%d succeeded=%d", failed, succeeded)
		}
		if succeeded == count {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("succeeded=%d/%d: %v", succeeded, count, ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}
	completed := time.Since(start)
	var facts struct{ Jobs, Attempts, Artifacts, FinalEvents int }
	err = pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM jobs),(SELECT count(*) FROM attempts),(SELECT count(*) FROM artifacts WHERE kind='OUTPUT' AND content_status='AVAILABLE'),(SELECT count(*) FROM attempt_events WHERE type='ATTEMPT_FINALIZED')`).Scan(&facts.Jobs, &facts.Attempts, &facts.Artifacts, &facts.FinalEvents)
	if err != nil || facts.Jobs != count || facts.Attempts != count || facts.Artifacts != count || facts.FinalEvents != count {
		t.Fatalf("durable facts=%+v err=%v", facts, err)
	}
	rows, err := pool.Query(ctx, `SELECT object_key,checksum_sha256,size_bytes FROM artifacts WHERE kind='OUTPUT'`)
	if err != nil {
		t.Fatal(err)
	}
	verified := 0
	for rows.Next() {
		var objectKey string
		var checksum []byte
		var size int64
		if err := rows.Scan(&objectKey, &checksum, &size); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(config.ObjectStoreRoot, filepath.FromSlash(objectKey)))
		hash := sha256.Sum256(data)
		if err != nil || int64(len(data)) != size || !bytes.Equal(hash[:], checksum) || !bytes.Equal(data, imageBytes) {
			rows.Close()
			t.Fatalf("stored image integrity failed: %v", err)
		}
		verified++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	readCount := 0
	for id := range ids {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/v1/jobs/"+id, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key.Token)
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Status string `json:"status"`
		}
		err = json.NewDecoder(resp.Body).Decode(&result)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || result.Status != "SUCCEEDED" {
			t.Fatalf("HTTP result status=%d job=%+v err=%v", resp.StatusCode, result, err)
		}
		readCount++
		if readCount == 3 {
			break
		}
	}
	permits, _, err = store.ReadPermitCount(ctx, domain, scheduling.PermitScopeChannel, channel)
	if err != nil || permits != 0 || active.Load() != 0 || submits.Load() != count {
		t.Fatalf("leaked/duplicate work permits=%d active=%d submits=%d err=%v", permits, active.Load(), submits.Load(), err)
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	t.Logf("BURST_RESULT accepted=%d succeeded=%d stored_images=%d upstream_peak=%d channel_peak=%d worker_instances=1 admission_p95_ms=%d peak_reached_ms=%d completed_ms=%d usage_100_rows_ms=%d heap_at_peak_mib=%.1f", len(ids), succeeded, verified, peak.Load(), count, latencies[count*95/100].Milliseconds(), atPeak.Milliseconds(), completed.Milliseconds(), usageLatency.Milliseconds(), float64(heap.HeapAlloc)/(1<<20))
}
