package redis

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestTransientOutputPubSubDeliversOnlyToLiveTenantJobSubscriber(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	tenantID := ulid.Make().String()
	jobID := ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, "ten_"+tenantID, "job_"+jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })

	descriptor := provider.TransientOutputDescriptor{
		Position:  2,
		ID:        ulid.Make().String(),
		MediaType: "image/webp",
		URL:       "https://cdn.example.test/result.webp?signature=secret",
	}
	if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: ulid.Make().String()}, descriptor); err == nil {
		t.Fatal("publisher accepted a job without a receiver")
	}
	select {
	case event := <-subscription.Events():
		t.Fatalf("received output for another Job: %+v", event)
	case <-time.After(50 * time.Millisecond):
	}

	if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err != nil {
		t.Fatal(err)
	}
	select {
	case event, open := <-subscription.Events():
		if !open || event.TenantID != tenantID || event.JobID != jobID || event.Output != descriptor {
			t.Fatalf("received event = %+v, open=%v", event, open)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for transient output")
	}

	channel, _, _, err := transientOutputChannel(tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if value := client.Get(ctx, channel).Val(); value == "" || value == descriptor.URL {
		t.Fatal("receiver registration must contain only a random channel")
	}
}

func TestTransientOutputPublisherRejectsInvalidDescriptor(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	err = store.PublishTransientOutput(context.Background(), provider.ExecutionSnapshot{
		TenantID: ulid.Make().String(),
		JobID:    ulid.Make().String(),
	}, provider.TransientOutputDescriptor{URL: "https://cdn.example.test/private.png?token=secret"})
	if err == nil {
		t.Fatal("invalid descriptor was published")
	}
}

func TestTransientReceiverReservationIsExclusiveAndReleased(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	first, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	firstChannel := client.Get(ctx, key).Val()
	if other, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID); err == nil {
		_ = other.Close()
		t.Fatal("a second receiver replaced the live request")
	}
	if got := client.Get(ctx, key).Val(); got != firstChannel {
		t.Fatal("failed reservation changed the active receiver")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if got := client.Exists(ctx, key).Val(); got != 0 {
		t.Fatal("closed subscription retained receiver registration")
	}
	second, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	if got := client.Get(ctx, key).Val(); got == firstChannel || got == "" {
		t.Fatal("new receiver did not get its own private channel")
	}
}

func TestTransientReceiverCancellationCleansRegistration(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	cancel()
	select {
	case _, open := <-subscription.Events():
		if open {
			t.Fatal("canceled subscription emitted an event")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled subscriber did not stop")
	}
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	if got := client.Exists(context.Background(), key).Val(); got != 0 {
		t.Fatal("canceled subscription retained receiver registration")
	}
}

func TestTransientReceiverCloseDoesNotDeleteAnotherOwner(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	t.Cleanup(func() { _ = client.Del(ctx, key).Err() })
	if err := client.Set(ctx, key, "replacement-owner", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if err := subscription.Close(); err != nil {
		t.Fatal(err)
	}
	if got := client.Get(ctx, key).Val(); got != "replacement-owner" {
		t.Fatal("old subscriber removed another receiver's registration")
	}
}

func TestTransientPublisherStopsWhenReceiverDoesNotAcknowledge(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	channel := "test-transient:" + ulid.Make().String()
	ctx := context.Background()
	raw := client.Subscribe(ctx, channel)
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.Set(ctx, key, channel, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Del(ctx, key).Err() })
	descriptor := provider.TransientOutputDescriptor{ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/result.png"}
	started := time.Now()
	if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err == nil {
		t.Fatal("unacknowledged delivery succeeded")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("acknowledgement timeout was not bounded: %s", elapsed)
	}
	cancelCtx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	started = time.Now()
	if err := store.PublishTransientOutput(cancelCtx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err == nil {
		t.Fatal("canceled delivery succeeded")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("canceled publish did not stop promptly: %s", elapsed)
	}
}

func TestTransientPublisherRejectsOversizedPayload(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 128)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	descriptor := provider.TransientOutputDescriptor{ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/result.png"}
	if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err == nil {
		t.Fatal("oversized payload was published")
	}
	select {
	case <-subscription.Events():
		t.Fatal("oversized payload reached subscriber")
	default:
	}
}

func TestTransientBase64RemainsOnlyInLiveDelivery(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	descriptor := provider.TransientOutputDescriptor{ID: ulid.Make().String(), MediaType: "image/png", Base64: "aW1hZ2UgYnl0ZXM="}
	if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-subscription.Events():
		if event.Output != descriptor {
			t.Fatal("Base64 output changed in transit")
		}
	case <-ctx.Done():
		t.Fatal("Base64 output was not delivered")
	}
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	keys, err := client.Keys(ctx, "m2:*"+tenantID+"*").Result()
	if err != nil || len(keys) != 1 || keys[0] != key {
		t.Fatalf("only receiver registration may persist; keys=%v, err=%v", keys, err)
	}
	if value := client.Get(ctx, key).Val(); value == "" || value == descriptor.Base64 {
		t.Fatal("receiver registration must not contain Base64 data")
	}
	if err := subscription.Close(); err != nil {
		t.Fatal(err)
	}
	if keys, err := client.Keys(ctx, "m2:*"+tenantID+"*").Result(); err != nil || len(keys) != 0 {
		t.Fatalf("completed request retained transient keys: %v, %v", keys, err)
	}
}

func TestTransientSubscriberRejectsMismatchedScope(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	channel := client.Get(ctx, key).Val()
	descriptor := provider.TransientOutputDescriptor{ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/image.png"}
	receipt, err := transientToken()
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range [][2]string{{ulid.Make().String(), jobID}, {tenantID, ulid.Make().String()}} {
		payload, err := json.Marshal(transientOutputMessage{TransientOutputEvent: provider.TransientOutputEvent{TenantID: scope[0], JobID: scope[1], Output: descriptor}, Receipt: receipt})
		if err != nil {
			t.Fatal(err)
		}
		if err := client.Publish(ctx, channel, payload).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-subscription.Events():
		if event.TenantID != tenantID || event.JobID != jobID {
			t.Fatal("subscriber accepted output belonging to another tenant or job")
		}
	case <-ctx.Done():
		t.Fatal("valid output was not delivered after rejected events")
	}
}

func TestTransientSubscriberDrainsLongResponses(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	const count = 270
	positions := make(chan []int, 1)
	go func() {
		var received []int
		for len(received) < count {
			select {
			case event, open := <-subscription.Events():
				if !open {
					positions <- received
					return
				}
				received = append(received, event.Output.Position)
			case <-ctx.Done():
				positions <- received
				return
			}
		}
		positions <- received
	}()
	for i := 0; i < count; i++ {
		descriptor := provider.TransientOutputDescriptor{Position: i, ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/image.png"}
		if err := store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, descriptor); err != nil {
			t.Fatalf("output %d: %v", i, err)
		}
	}
	select {
	case received := <-positions:
		if len(received) != count {
			t.Fatalf("received %d of %d outputs", len(received), count)
		}
		for i, position := range received {
			if i != position {
				t.Fatal("transient output order changed")
			}
		}
	case <-ctx.Done():
		t.Fatal("long response was not fully delivered")
	}
}

func TestTransientConcurrentPublishersReceiveTheirOwnAcknowledgements(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(ctx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	const count = 16
	received := make(chan provider.TransientOutputDescriptor, count)
	go func() {
		for event := range subscription.Events() {
			received <- event.Output
		}
		close(received)
	}()
	outputs := make([]provider.TransientOutputDescriptor, count)
	errors := make(chan error, count)
	var publishers sync.WaitGroup
	for i := range outputs {
		outputs[i] = provider.TransientOutputDescriptor{Position: i, ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/image.png"}
		publishers.Go(func() {
			errors <- store.PublishTransientOutput(ctx, provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}, outputs[i])
		})
	}
	publishers.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatalf("concurrent publication was not acknowledged: %v", err)
		}
	}
	if err := subscription.Close(); err != nil {
		t.Fatal(err)
	}
	seen := make(map[int]bool, count)
	for output := range received {
		if output.Position < 0 || output.Position >= count || seen[output.Position] || outputs[output.Position] != output {
			t.Fatal("concurrent outputs were duplicated, changed, or acknowledged for another publication")
		}
		seen[output.Position] = true
	}
	if len(seen) != count {
		t.Fatalf("received %d outputs after %d successful acknowledgements", len(seen), count)
	}
}

func TestTransientCancellationUnblocksFullReceiverQueue(t *testing.T) {
	client, _, _ := newRedisFixture(t)
	store, err := NewProgressStore(client, 1024)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	receiverCtx, cancelReceiver := context.WithCancel(ctx)
	defer cancelReceiver()
	tenantID, jobID := ulid.Make().String(), ulid.Make().String()
	subscription, err := store.SubscribeTransientOutputs(receiverCtx, tenantID, jobID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = subscription.Close() })
	snapshot := provider.ExecutionSnapshot{TenantID: tenantID, JobID: jobID}
	first := provider.TransientOutputDescriptor{ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/first.png"}
	if err := store.PublishTransientOutput(ctx, snapshot, first); err != nil {
		t.Fatal(err)
	}
	// Leave the first output in the bounded queue. The second publication
	// must wait for the consumer before it can receive an acknowledgement.
	second := provider.TransientOutputDescriptor{Position: 1, ID: ulid.Make().String(), MediaType: "image/png", URL: "https://cdn.example.test/second.png"}
	published := make(chan error, 1)
	go func() { published <- store.PublishTransientOutput(ctx, snapshot, second) }()
	select {
	case err := <-published:
		t.Fatalf("publication bypassed a full receiver queue: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancelReceiver()
	closed := make(chan struct{})
	go func() {
		_ = subscription.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("canceling a full receiver queue blocked subscription cleanup")
	}
	key, _, _, _ := transientOutputChannel(tenantID, jobID)
	if client.Exists(ctx, key).Val() != 0 {
		t.Fatal("canceled full receiver retained its lease")
	}
	var delivered []provider.TransientOutputDescriptor
	for event := range subscription.Events() {
		delivered = append(delivered, event.Output)
	}
	if len(delivered) != 1 || delivered[0] != first {
		t.Fatal("cancellation acknowledged an output that never entered the receiver queue")
	}
	select {
	case err := <-published:
		if err == nil {
			t.Fatal("unconsumed output was acknowledged after receiver cancellation")
		}
	case <-ctx.Done():
		t.Fatal("publisher did not stop after receiver cancellation")
	}
}
