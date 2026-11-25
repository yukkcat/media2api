package webhook

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/egress"
)

func TestWebhookProxyPreservesValidatedDestinationAndFailsClosed(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	done := make(chan struct{})
	secret := []byte("test-only-signing-key")
	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer func() { _ = connection.Close() }()
				_ = connection.SetDeadline(time.Now().Add(2 * time.Second))
				requests.Add(1)
				reader := bufio.NewReader(connection)
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Error(err)
					return
				}
				if strings.TrimSpace(line) != "POST http://callback.example/callback?event=1 HTTP/1.1" {
					t.Errorf("proxy request line = %q, want original hostname", line)
				}
				headers, err := textproto.NewReader(reader).ReadMIMEHeader()
				if err != nil {
					t.Error(err)
					return
				}
				if headers.Get("Host") != "callback.example" {
					t.Errorf("Host = %q, want original hostname", headers.Get("Host"))
				}
				length, err := strconv.Atoi(headers.Get("Content-Length"))
				if err != nil || length < 0 || length > 1024 {
					t.Errorf("invalid body length %q", headers.Get("Content-Length"))
					return
				}
				body := make([]byte, length)
				if _, err = io.ReadFull(reader, body); err != nil {
					t.Error(err)
					return
				}
				if string(body) != `{"ok":true}` || !VerifySignature(secret, headers.Get("X-Media2API-Timestamp"), body, headers.Get("X-Media2API-Signature")) {
					t.Error("proxy changed signed webhook payload")
				}
				_, _ = io.WriteString(connection, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
			}()
		}
	}()
	t.Cleanup(func() { _ = listener.Close(); <-done })
	selectionFailure := errors.New("proxy configuration unavailable")
	for _, test := range []struct {
		name          string
		addresses     []net.IPAddr
		selectionErr  error
		wantErr       error
		wantSelection int32
		wantHTTP      int32
	}{
		{name: "public destination uses selected proxy", addresses: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, wantSelection: 1, wantHTTP: 1},
		{name: "selection error cannot fall back to direct", addresses: []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, selectionErr: selectionFailure, wantErr: selectionFailure, wantSelection: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			beforeRequests := requests.Load()
			var selections atomic.Int32
			sender, err := NewHTTPSender(HTTPSenderConfig{
				HTTPTimeout: 2 * time.Second,
				Resolver:    proxyTestResolver(test.addresses),
				Egress: egress.NewFactory(egress.Selector{URL: func(context.Context) (string, error) {
					selections.Add(1)
					return "http://" + listener.Addr().String(), test.selectionErr
				}}),
			})
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now()
			delivery := Delivery{ID: "proxy-test", TenantID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", JobID: "01ARZ3NDEKTSV4RRFFQ69G5FAW", EventType: EventJobSucceeded, TargetURL: "http://callback.example/callback?event=1", Payload: []byte(`{"ok":true}`), Status: StatusPending, CreatedAt: now, UpdatedAt: now, NextAttemptAt: now}
			result, err := sender.Send(context.Background(), delivery, secret)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("Send() error = %v, want %v", err, test.wantErr)
			}
			if err == nil && result.HTTPStatus != http.StatusNoContent {
				t.Fatalf("status = %d", result.HTTPStatus)
			}
			if selections.Load() != test.wantSelection || requests.Load()-beforeRequests != test.wantHTTP {
				t.Fatalf("selection=%d proxy requests=%d, want selection=%d requests=%d", selections.Load(), requests.Load()-beforeRequests, test.wantSelection, test.wantHTTP)
			}
		})
	}
}

type proxyTestResolver []net.IPAddr

func (resolver proxyTestResolver) LookupIPAddr(context.Context, string) ([]net.IPAddr, error) {
	return append([]net.IPAddr(nil), resolver...), nil
}
