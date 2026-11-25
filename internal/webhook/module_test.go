package webhook

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	webhookTestTenant = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	webhookTestJob    = "01ARZ3NDEKTSV4RRFFQ69G5FAW"
)

var webhookTestNow = time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC)

func TestModuleDeliversSuccessfulResponse(t *testing.T) {
	repository := &webhookRepositoryStub{claims: []Delivery{claimedWebhookDelivery(1)}}
	secrets := &webhookSecretStub{value: []byte("test-secret")}
	sender := &webhookSenderStub{result: SendResult{HTTPStatus: 204}}
	module := newWebhookTestModule(t, repository, secrets, sender, 2)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Claimed: 1, Delivered: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	if sender.calls.Load() != 1 || secrets.calls.Load() != 1 {
		t.Fatalf("sender calls = %d, secret calls = %d; want one each", sender.calls.Load(), secrets.calls.Load())
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.completed) != 1 || repository.completed[0].HTTPStatus != 204 {
		t.Fatalf("completion requests = %+v", repository.completed)
	}
	if len(repository.retried) != 0 || len(repository.deadLettered) != 0 {
		t.Fatalf("unexpected failure transitions: retries=%+v dead_letters=%+v", repository.retried, repository.deadLettered)
	}
}

func TestModuleRetriesTransientFailure(t *testing.T) {
	repository := &webhookRepositoryStub{claims: []Delivery{claimedWebhookDelivery(1)}}
	sender := &webhookSenderStub{err: errors.New("connection reset")}
	module := newWebhookTestModule(t, repository, &webhookSecretStub{value: []byte("secret")}, sender, 3)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Claimed: 1, Retried: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.retried) != 1 {
		t.Fatalf("retry requests = %+v", repository.retried)
	}
	retry := repository.retried[0]
	if retry.ErrorCode != "webhook_request_failed" || retry.HTTPStatus != 0 || retry.RetryAfter < time.Millisecond {
		t.Fatalf("retry request = %+v", retry)
	}
	if len(repository.deadLettered) != 0 {
		t.Fatalf("unexpected dead-letter request = %+v", repository.deadLettered)
	}
}

func TestModuleDeadLettersPermanentHTTPFailure(t *testing.T) {
	repository := &webhookRepositoryStub{claims: []Delivery{claimedWebhookDelivery(1)}}
	sender := &webhookSenderStub{result: SendResult{HTTPStatus: 400, ResponseBody: "bad signature"}}
	module := newWebhookTestModule(t, repository, &webhookSecretStub{value: []byte("secret")}, sender, 3)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Claimed: 1, DeadLettered: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.deadLettered) != 1 || repository.deadLettered[0].ErrorCode != "webhook_http_400" {
		t.Fatalf("dead-letter requests = %+v", repository.deadLettered)
	}
	if len(repository.retried) != 0 {
		t.Fatalf("unexpected retry requests = %+v", repository.retried)
	}
}

func TestModuleDeadLettersWhenAttemptBudgetIsExhausted(t *testing.T) {
	const maxAttempts = 3
	repository := &webhookRepositoryStub{claims: []Delivery{claimedWebhookDelivery(maxAttempts)}}
	sender := &webhookSenderStub{err: errors.New("upstream unavailable")}
	module := newWebhookTestModule(t, repository, &webhookSecretStub{value: []byte("secret")}, sender, maxAttempts)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats != (Stats{Claimed: 1, DeadLettered: 1}) {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.retried) != 0 || len(repository.deadLettered) != 1 {
		t.Fatalf("transitions: retries=%+v dead_letters=%+v", repository.retried, repository.deadLettered)
	}
}

func TestModuleDoesNotSendWithoutSigningSecret(t *testing.T) {
	repository := &webhookRepositoryStub{claims: []Delivery{claimedWebhookDelivery(1)}}
	secrets := &webhookSecretStub{err: ErrSecretUnavailable}
	sender := &webhookSenderStub{result: SendResult{HTTPStatus: 204}}
	module := newWebhookTestModule(t, repository, secrets, sender, 2)

	stats, err := module.RunOnce(context.Background())
	if err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if stats.Retried != 1 || sender.calls.Load() != 0 {
		t.Fatalf("stats = %+v, sender calls = %d", stats, sender.calls.Load())
	}
	repository.mu.Lock()
	defer repository.mu.Unlock()
	if len(repository.retried) != 1 || repository.retried[0].ErrorCode != "signing_secret_unavailable" {
		t.Fatalf("retry requests = %+v", repository.retried)
	}
}

func TestModuleDoesNotOverwriteAfterLeaseLoss(t *testing.T) {
	repository := &webhookRepositoryStub{
		claims:  []Delivery{claimedWebhookDelivery(1)},
		markErr: ErrLeaseLost,
	}
	module := newWebhookTestModule(t, repository, &webhookSecretStub{value: []byte("secret")}, &webhookSenderStub{result: SendResult{HTTPStatus: 200}}, 2)

	stats, err := module.RunOnce(context.Background())
	if err == nil || !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("RunOnce() error = %v, want lease loss", err)
	}
	if stats.Delivered != 0 || stats.Retried != 0 || stats.DeadLettered != 0 {
		t.Fatalf("RunOnce() stats = %+v", stats)
	}
}

func TestModuleBoundsConcurrentSends(t *testing.T) {
	const (
		concurrency = 3
		claims      = 9
	)
	deliveries := make([]Delivery, claims)
	for index := range deliveries {
		deliveries[index] = claimedWebhookDelivery(1)
		deliveries[index].ID = deliveries[index].ID + string(rune('a'+index))
	}
	repository := &webhookRepositoryStub{claims: deliveries}
	secrets := &webhookSecretStub{value: []byte("secret")}
	started := make(chan struct{}, claims)
	release := make(chan struct{})
	var active atomic.Int32
	var maximum atomic.Int32
	sender := &webhookSenderStub{fn: func(ctx context.Context, _ Delivery, _ []byte) (SendResult, error) {
		current := active.Add(1)
		for {
			observed := maximum.Load()
			if current <= observed || maximum.CompareAndSwap(observed, current) {
				break
			}
		}
		started <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			active.Add(-1)
			return SendResult{}, ctx.Err()
		}
		active.Add(-1)
		return SendResult{HTTPStatus: 204}, nil
	}}
	module := newWebhookTestModule(t, repository, secrets, sender, concurrency)

	result := make(chan struct {
		stats Stats
		err   error
	}, 1)
	go func() {
		stats, err := module.RunOnce(context.Background())
		result <- struct {
			stats Stats
			err   error
		}{stats: stats, err: err}
	}()
	for index := 0; index < concurrency; index++ {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for bounded sender concurrency")
		}
	}
	close(release)
	select {
	case outcome := <-result:
		if outcome.err != nil || outcome.stats.Delivered != claims {
			t.Fatalf("RunOnce() = stats %+v, error %v", outcome.stats, outcome.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Webhook workers")
	}
	if maximum.Load() != concurrency {
		t.Fatalf("maximum sender concurrency = %d, want %d", maximum.Load(), concurrency)
	}
}

func TestClassifyFailurePolicy(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		result    SendResult
		retryable bool
		code      string
	}{
		{name: "network", err: errors.New("dial failed"), retryable: true, code: "webhook_request_failed"},
		{name: "target", err: ErrTargetRejected, retryable: false, code: "target_rejected"},
		{name: "rate limited", result: SendResult{HTTPStatus: 429}, retryable: true, code: "webhook_http_429"},
		{name: "client error", result: SendResult{HTTPStatus: 404}, retryable: false, code: "webhook_http_404"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			code, _, _, retryable := classifyFailure(test.err, test.result)
			if code != test.code || retryable != test.retryable {
				t.Fatalf("classifyFailure() = code %q, retryable %v", code, retryable)
			}
		})
	}
}

func TestConfigRejectsLeaseTooShortForBatchWaves(t *testing.T) {
	config := webhookTestConfig(2)
	config.BatchSize = 8
	config.Lease = 8 * time.Second
	config.OperationTimeout = time.Second
	if err := config.Validate(); err == nil {
		t.Fatal("Config.Validate() accepted a lease shorter than claim/network/state waves")
	}
}

func newWebhookTestModule(t *testing.T, repository Repository, secrets SecretResolver, sender Sender, concurrency int) *Module {
	t.Helper()
	module, err := NewModule(webhookTestConfig(concurrency), repository, secrets, sender,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	return module
}

func webhookTestConfig(concurrency int) Config {
	return Config{
		Owner: "webhook-test-owner", BatchSize: 9, Concurrency: concurrency,
		Lease: 5 * time.Second, OperationTimeout: 50 * time.Millisecond,
		HTTPTimeout: 25 * time.Millisecond, PollInterval: time.Millisecond,
		MinimumBackoff: time.Millisecond, MaximumBackoff: 20 * time.Millisecond,
		MaxAttempts: 3, MaxResponseBytes: 1024, RequireHTTPS: true,
	}
}

func claimedWebhookDelivery(attempt int) Delivery {
	return Delivery{
		ID: "delivery-test", TenantID: webhookTestTenant, JobID: webhookTestJob,
		EventType: EventJobSucceeded, TargetURL: "https://example.com/callback",
		SecretRef: "callback", Payload: []byte(`{"event":"job.succeeded"}`),
		Status: StatusDelivering, AttemptCount: attempt, LeaseOwner: "webhook-test-owner",
		LeaseExpiresAt: webhookTestNow.Add(time.Minute), NextAttemptAt: webhookTestNow,
		CreatedAt: webhookTestNow, UpdatedAt: webhookTestNow,
	}
}

type webhookRepositoryStub struct {
	mu            sync.Mutex
	claims        []Delivery
	completed     []CompleteRequest
	retried       []RetryRequest
	deadLettered  []DeadLetterRequest
	markErr       error
	retryErr      error
	deadLetterErr error
}

func (stub *webhookRepositoryStub) DeadLetterExhausted(context.Context, int) (int, error) {
	return 0, nil
}

func (stub *webhookRepositoryStub) Claim(context.Context, ClaimRequest) ([]Delivery, error) {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	result := make([]Delivery, len(stub.claims))
	for index, delivery := range stub.claims {
		result[index] = delivery
		result[index].Payload = append([]byte(nil), delivery.Payload...)
	}
	return result, nil
}

func (stub *webhookRepositoryStub) MarkDelivered(_ context.Context, request CompleteRequest) error {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	stub.completed = append(stub.completed, request)
	return stub.markErr
}

func (stub *webhookRepositoryStub) Retry(_ context.Context, request RetryRequest) error {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	stub.retried = append(stub.retried, request)
	return stub.retryErr
}

func (stub *webhookRepositoryStub) DeadLetter(_ context.Context, request DeadLetterRequest) error {
	stub.mu.Lock()
	defer stub.mu.Unlock()
	stub.deadLettered = append(stub.deadLettered, request)
	return stub.deadLetterErr
}

func (stub *webhookRepositoryStub) Replay(context.Context, ReplayRequest) error { return nil }

func (stub *webhookRepositoryStub) Get(context.Context, GetRequest) (Delivery, error) {
	return Delivery{}, ErrNotFound
}

type webhookSecretStub struct {
	value []byte
	err   error
	calls atomic.Int32
}

func (stub *webhookSecretStub) Resolve(context.Context, string) ([]byte, error) {
	stub.calls.Add(1)
	if stub.err != nil {
		return nil, stub.err
	}
	return append([]byte(nil), stub.value...), nil
}

type webhookSenderStub struct {
	result SendResult
	err    error
	fn     func(context.Context, Delivery, []byte) (SendResult, error)
	calls  atomic.Int32
}

func (stub *webhookSenderStub) Send(ctx context.Context, delivery Delivery, secret []byte) (SendResult, error) {
	stub.calls.Add(1)
	if stub.fn != nil {
		return stub.fn(ctx, delivery, secret)
	}
	return stub.result, stub.err
}

var _ Repository = (*webhookRepositoryStub)(nil)
var _ SecretResolver = (*webhookSecretStub)(nil)
var _ Sender = (*webhookSenderStub)(nil)
