package httpx

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/provider"
)

func TestStreamDeliversPartialBeforeUpstreamFinishes(t *testing.T) {
	partial := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: image_generation.partial_image\r\ndata: {\"partial_image_index\":0}\r\n\r\n")
		w.(http.Flusher).Flush()
		select {
		case <-partial:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, "data: {\"done\":true}\n\n")
	}))
	defer server.Close()
	client, err := New(Config{Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	events := 0
	exchange, err := client.DoStream(context.Background(), Request{Method: http.MethodPost, URL: server.URL}, func(_ context.Context, event provider.StreamEvent) error {
		events++
		if events == 1 {
			if event.Event != "image_generation.partial_image" || string(event.Data) != `{"partial_image_index":0}` {
				t.Errorf("partial=%+v", event)
			}
			close(partial)
		}
		return nil
	})
	if err != nil || exchange.Err != nil || events != 2 || !exchange.ResponseComplete() {
		t.Fatalf("exchange=%+v err=%v events=%d", exchange, err, events)
	}
	if !strings.Contains(string(exchange.Body), `{"done":true}`) {
		t.Fatal("final decode body was not retained")
	}
}

func TestStreamNeverPublishesFrameOverByteBudget(t *testing.T) {
	calls := 0
	_, err := readStream(context.Background(), strings.NewReader("data: {\"x\":\""+strings.Repeat("x", 128)+"\"}\n\n"), 32, func(context.Context, provider.StreamEvent) error { calls++; return nil })
	if !errors.Is(err, ErrResponseTooLarge) || calls != 0 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
