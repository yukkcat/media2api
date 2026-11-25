package redis

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
	goredis "github.com/redis/go-redis/v9"
	"github.com/yukkcat/media2api/internal/provider"
)

const transientOutputChannelSize = 1
const transientAckTimeout = 2 * time.Second
const transientReceiverTTL = 30 * time.Minute

var removeTransientReceiver = goredis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

var renewTransientReceiver = goredis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ARGV[2])
end
return 0
`)

type transientOutputMessage struct {
	provider.TransientOutputEvent
	Receipt string `json:"receipt"`
}

func transientToken() (string, error) {
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return "", fmt.Errorf("generate transient output token")
	}
	return hex.EncodeToString(token[:]), nil
}

// PublishTransientOutput uses Redis Pub/Sub only. The event is never written
// to a Redis key or stream and is available only to a live subscriber.
func (store *ProgressStore) PublishTransientOutput(ctx context.Context, snapshot provider.ExecutionSnapshot, output provider.TransientOutputDescriptor) error {
	if store == nil || store.client == nil {
		return fmt.Errorf("transient output publisher is unavailable")
	}
	if err := output.Validate(); err != nil {
		return err
	}
	key, tenantID, jobID, err := transientOutputChannel(snapshot.TenantID, snapshot.JobID)
	if err != nil {
		return err
	}
	channel, err := store.client.Get(ctx, key).Result()
	if err != nil || channel == "" {
		return fmt.Errorf("transient output receiver is unavailable")
	}
	receipt, err := transientToken()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(transientOutputMessage{
		TransientOutputEvent: provider.TransientOutputEvent{TenantID: tenantID, JobID: jobID, Output: output},
		Receipt:              receipt,
	})
	if err != nil {
		return fmt.Errorf("encode transient output event")
	}
	if int64(len(payload)) > store.maxBytes {
		return fmt.Errorf("transient output exceeds delivery limit")
	}

	ack := store.client.Subscribe(ctx, channel+":ack:"+receipt)
	defer func() { _ = ack.Close() }()
	// Closing the socket interrupts reads even when a caller supplied a Redis
	// client that does not enable context-based socket deadlines.
	stopClose := context.AfterFunc(ctx, func() { _ = ack.Close() })
	defer stopClose()
	if _, err := ack.ReceiveTimeout(ctx, transientAckTimeout); err != nil {
		return fmt.Errorf("subscribe to transient output acknowledgement")
	}
	ackEvents := ack.Channel(goredis.WithChannelSize(1))
	count, err := store.client.Publish(ctx, channel, payload).Result()
	if err != nil || count != 1 {
		return fmt.Errorf("transient output receiver is unavailable")
	}
	ackCtx, cancel := context.WithTimeout(ctx, transientAckTimeout)
	defer cancel()
	select {
	case message, open := <-ackEvents:
		if !open || message.Payload != receipt {
			return fmt.Errorf("transient output was not acknowledged")
		}
		return nil
	case <-ackCtx.Done():
		return fmt.Errorf("transient output was not acknowledged: %w", ackCtx.Err())
	}
}

// SubscribeTransientOutputs reserves one private receiver before Job admission.
// Its Redis key contains only a random channel name, never image data or URLs.
func (store *ProgressStore) SubscribeTransientOutputs(ctx context.Context, tenantID, jobID string) (provider.TransientOutputSubscription, error) {
	if store == nil || store.client == nil {
		return nil, fmt.Errorf("transient output subscriber is unavailable")
	}
	key, tenantID, jobID, err := transientOutputChannel(tenantID, jobID)
	if err != nil {
		return nil, err
	}
	token, err := transientToken()
	if err != nil {
		return nil, err
	}
	channel := "m2:transient-output:private:" + token
	pubsub := store.client.Subscribe(ctx, channel)
	stopClose := context.AfterFunc(ctx, func() { _ = pubsub.Close() })
	if _, err := pubsub.ReceiveTimeout(ctx, transientAckTimeout); err != nil {
		stopClose()
		_ = pubsub.Close()
		return nil, fmt.Errorf("subscribe to transient outputs")
	}
	registered, err := store.client.SetNX(ctx, key, channel, transientReceiverTTL).Result()
	if err != nil || !registered {
		stopClose()
		_ = pubsub.Close()
		// A failed reply can still have committed SET NX on the server.
		cleanupCtx, cancel := context.WithTimeout(context.Background(), transientAckTimeout)
		defer cancel()
		_ = removeTransientReceiver.Run(cleanupCtx, store.client, []string{key}, channel).Err()
		return nil, fmt.Errorf("reserve transient output receiver")
	}
	stopClose()
	subscriptionCtx, cancel := context.WithCancel(ctx)
	events := make(chan provider.TransientOutputEvent, transientOutputChannelSize)
	subscription := &transientOutputSubscription{
		pubsub:   pubsub,
		client:   store.client,
		key:      key,
		channel:  channel,
		maxBytes: store.maxBytes,
		cancel:   cancel,
		events:   events,
		done:     make(chan struct{}),
	}
	go subscription.read(subscriptionCtx, events, tenantID, jobID)
	return subscription, nil
}

type transientOutputSubscription struct {
	pubsub   *goredis.PubSub
	client   *goredis.Client
	key      string
	channel  string
	maxBytes int64
	cancel   context.CancelFunc
	events   <-chan provider.TransientOutputEvent
	done     chan struct{}
	once     sync.Once
}

func (subscription *transientOutputSubscription) Events() <-chan provider.TransientOutputEvent {
	return subscription.events
}

func (subscription *transientOutputSubscription) Close() error {
	subscription.once.Do(subscription.cancel)
	<-subscription.done
	return nil
}

func (subscription *transientOutputSubscription) read(ctx context.Context, events chan<- provider.TransientOutputEvent, tenantID, jobID string) {
	defer close(subscription.done)
	defer close(events)
	defer func() {
		_ = subscription.pubsub.Close()
		cleanupCtx, cancel := context.WithTimeout(context.Background(), transientAckTimeout)
		defer cancel()
		_ = removeTransientReceiver.Run(cleanupCtx, subscription.client, []string{subscription.key}, subscription.channel).Err()
	}()
	rawEvents := subscription.pubsub.Channel(goredis.WithChannelSize(transientOutputChannelSize))
	renew := time.NewTicker(transientReceiverTTL / 3)
	defer renew.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-renew.C:
			renewCtx, cancel := context.WithTimeout(ctx, transientAckTimeout)
			owned, err := renewTransientReceiver.Run(renewCtx, subscription.client, []string{subscription.key}, subscription.channel, transientReceiverTTL.Milliseconds()).Int()
			cancel()
			if err != nil || owned != 1 {
				return
			}
		case message, open := <-rawEvents:
			if !open {
				return
			}
			if int64(len(message.Payload)) > subscription.maxBytes {
				continue
			}
			var event transientOutputMessage
			if err := json.Unmarshal([]byte(message.Payload), &event); err != nil || event.TenantID != tenantID ||
				event.JobID != jobID || event.Output.Validate() != nil || len(event.Receipt) != 64 {
				continue
			}
			if _, err := hex.DecodeString(event.Receipt); err != nil {
				continue
			}
			select {
			case events <- event.TransientOutputEvent:
				ackCtx, cancel := context.WithTimeout(ctx, transientAckTimeout)
				_ = subscription.client.Publish(ackCtx, subscription.channel+":ack:"+event.Receipt, event.Receipt).Err()
				cancel()
			case <-ctx.Done():
				return
			}
		}
	}
}

func transientOutputChannel(tenantID, jobID string) (channel, canonicalTenantID, canonicalJobID string, err error) {
	tenantID = strings.TrimPrefix(tenantID, "ten_")
	jobID = strings.TrimPrefix(jobID, "job_")
	if _, parseErr := ulid.ParseStrict(tenantID); parseErr != nil {
		return "", "", "", fmt.Errorf("invalid transient output tenant")
	}
	if _, parseErr := ulid.ParseStrict(jobID); parseErr != nil {
		return "", "", "", fmt.Errorf("invalid transient output job")
	}
	return "m2:transient-output:job:{" + tenantID + ":" + jobID + "}", tenantID, jobID, nil
}
