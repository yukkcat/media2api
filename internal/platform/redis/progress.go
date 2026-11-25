package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/yukkcat/media2api/internal/provider"
)

// ProgressStore is a short-lived presentation cache, never a durable Job
// authority. Losing it cannot trigger another upstream request. Final output
// is reconstructed from durable Artifacts, including after this cache expires.
type ProgressStore struct {
	client   *goredis.Client
	maxBytes int64
	ttl      time.Duration
}

func NewProgressStore(client *goredis.Client, maxBytes int64) (*ProgressStore, error) {
	if client == nil || maxBytes < 1 {
		return nil, fmt.Errorf("progress store requires a client and positive byte limit")
	}
	return &ProgressStore{client: client, maxBytes: maxBytes, ttl: 10 * time.Minute}, nil
}

// Both keys share a cluster hash tag. The script atomically bounds byte and
// event counts; it never trims older frames and silently loses a live image.
var publishProgress = goredis.NewScript(`
local used = tonumber(redis.call('GET', KEYS[2]) or '0')
if used + string.len(ARGV[1]) > tonumber(ARGV[2]) or redis.call('XLEN', KEYS[1]) >= 256 then
  return redis.error_reply('progress limit exceeded')
end
local id = redis.call('XADD', KEYS[1], '*', 'payload', ARGV[1])
redis.call('SET', KEYS[2], used + string.len(ARGV[1]), 'EX', ARGV[3])
redis.call('EXPIRE', KEYS[1], ARGV[3])
return id
`)

func (store *ProgressStore) Publish(ctx context.Context, snapshot provider.ExecutionSnapshot, event provider.StreamEvent) error {
	if store == nil {
		return nil
	}
	key, err := progressKey(snapshot.TenantID, snapshot.JobID)
	if err != nil {
		return err
	}
	if strings.ContainsAny(event.Event, "\r\n") || len(event.Event) > 128 || !json.Valid(event.Data) {
		return fmt.Errorf("invalid progress event")
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if int64(len(payload)) > store.maxBytes {
		return fmt.Errorf("progress event exceeds limit")
	}
	return publishProgress.Run(ctx, store.client, []string{key, key + ":bytes"}, payload, store.maxBytes, int64(store.ttl/time.Second)).Err()
}

func (store *ProgressStore) ReadProgress(ctx context.Context, tenantID, jobID, after string) ([]provider.ProgressEvent, error) {
	if store == nil {
		return nil, nil
	}
	key, err := progressKey(tenantID, jobID)
	if err != nil {
		return nil, err
	}
	start := "-"
	if after != "" {
		parts := strings.Split(after, "-")
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid progress cursor")
		}
		for _, part := range parts {
			if _, err := strconv.ParseUint(part, 10, 64); err != nil {
				return nil, fmt.Errorf("invalid progress cursor")
			}
		}
		start = "(" + after
	}
	rows, err := store.client.XRangeN(ctx, key, start, "+", 32).Result()
	if err != nil {
		return nil, err
	}
	events := make([]provider.ProgressEvent, 0, len(rows))
	for _, row := range rows {
		payload, ok := row.Values["payload"].(string)
		if !ok {
			return nil, fmt.Errorf("invalid progress record")
		}
		var event provider.StreamEvent
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return nil, fmt.Errorf("invalid progress record")
		}
		events = append(events, provider.ProgressEvent{Cursor: row.ID, Event: event})
	}
	return events, nil
}

func progressKey(tenantID, jobID string) (string, error) {
	tenantID = strings.TrimPrefix(tenantID, "ten_")
	jobID = strings.TrimPrefix(jobID, "job_")
	if _, err := ulid.ParseStrict(tenantID); err != nil {
		return "", fmt.Errorf("invalid progress tenant")
	}
	if _, err := ulid.ParseStrict(jobID); err != nil {
		return "", fmt.Errorf("invalid progress job")
	}
	return "m2:progress:{" + tenantID + ":" + jobID + "}", nil
}
