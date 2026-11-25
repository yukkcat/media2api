package httpserver

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestSlowResponseReaderReleasesHandler(t *testing.T) {
	finished := make(chan error, 1)
	serverSide, conn := net.Pipe()
	listener := &singleConnListener{conn: serverSide, closed: make(chan struct{})}
	server := &http.Server{Handler: boundResponseWrites(50 * time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, err := w.Write(make([]byte, 32<<10))
		finished <- err
	}))}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		if err := server.Close(); err != nil {
			t.Errorf("close response server: %v", err)
		}
	}()
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close response reader: %v", err)
		}
	}()
	if _, err := fmt.Fprint(conn, "GET / HTTP/1.1\r\nHost: localhost\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("stalled reader did not produce a bounded write failure")
		}
	case <-time.After(3 * time.Second):
		_ = conn.Close()
		t.Fatal("stalled reader kept the response handler occupied")
	}
}

// net.Pipe guarantees backpressure without depending on platform-specific TCP
// loopback buffering. Serve still runs the real net/http connection lifecycle.
type singleConnListener struct {
	conn     net.Conn
	accepted bool
	closed   chan struct{}
	once     sync.Once
}

func (listener *singleConnListener) Accept() (net.Conn, error) {
	if !listener.accepted {
		listener.accepted = true
		return listener.conn, nil
	}
	<-listener.closed
	return nil, net.ErrClosed
}

func (listener *singleConnListener) Close() error {
	listener.once.Do(func() { close(listener.closed) })
	return nil
}

func (listener *singleConnListener) Addr() net.Addr { return listener.conn.LocalAddr() }

func TestWriteBudgetStartsAfterGenerationAndResetsForStreamEvents(t *testing.T) {
	for _, protocol := range []struct {
		name        string
		enableHTTP2 bool
		major       int
	}{
		{name: "HTTP1", major: 1},
		{name: "HTTP2", enableHTTP2: true, major: 2},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(boundResponseWrites(100 * time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				time.Sleep(150 * time.Millisecond)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: first\n\n")
				if err := http.NewResponseController(w).Flush(); err != nil {
					return
				}
				time.Sleep(150 * time.Millisecond)
				_, _ = io.WriteString(w, "data: final\n\n")
				_ = http.NewResponseController(w).Flush()
			})))
			server.EnableHTTP2 = protocol.enableHTTP2
			server.StartTLS()
			defer server.Close()
			client := server.Client()
			client.Timeout = 3 * time.Second
			response, err := client.Get(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := response.Body.Close(); err != nil {
					t.Errorf("close streaming response: %v", err)
				}
			}()
			if response.ProtoMajor != protocol.major {
				t.Fatalf("unexpected response protocol: %s", response.Proto)
			}
			reader := bufio.NewReader(response.Body)
			body, err := io.ReadAll(reader)
			if err != nil || string(body) != "data: first\n\ndata: final\n\n" {
				t.Fatalf("long generation/quiet stream interrupted: %q %v", body, err)
			}
		})
	}
}

func TestHTTP2SlowResponseReaderReleasesHandlerAfterQuietStream(t *testing.T) {
	finished := make(chan error, 1)
	server := httptest.NewUnstartedServer(boundResponseWrites(100 * time.Millisecond)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			finished <- err
			return
		}
		time.Sleep(150 * time.Millisecond)
		// Exceed the client's stream receive window while it leaves the body unread.
		_, err := w.Write(make([]byte, 32<<20))
		finished <- err
	})))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close stalled streaming response: %v", err)
		}
	}()
	if response.ProtoMajor != 2 {
		t.Fatalf("unexpected response protocol: %s", response.Proto)
	}
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("stalled HTTP/2 reader did not produce a bounded write failure")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stalled HTTP/2 reader kept the response handler occupied")
	}
}
