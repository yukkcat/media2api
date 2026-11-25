package httpserver

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestReadDeadlineReleasesSlowRequestBody(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			http.Error(w, "request body timed out", http.StatusRequestTimeout)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server := New("127.0.0.1:0", time.Second, slog.Default(), "test", handler)
	if server.httpServer.ReadTimeout <= 0 {
		t.Fatal("production server has no request-body read deadline")
	}
	server.httpServer.ReadTimeout = 100 * time.Millisecond
	live := httptest.NewUnstartedServer(server.httpServer.Handler)
	live.Config = server.httpServer
	live.Start()
	defer live.Close()
	connection, err := net.DialTimeout("tcp", live.Listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = connection.Close() }()
	if err := connection.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprint(connection, "POST /slow HTTP/1.1\r\nHost: localhost\r\nContent-Length: 4\r\nConnection: close\r\n\r\na"); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(connection), nil)
	if err != nil {
		t.Fatalf("slow body did not release the handler: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusRequestTimeout {
		t.Fatalf("slow-body status = %d, want 408", response.StatusCode)
	}
}

func TestReadDeadlineDoesNotCancelCompletedBodyWait(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case <-time.After(150 * time.Millisecond):
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
			http.Error(w, "wait canceled", http.StatusGatewayTimeout)
		}
	})
	server := New("127.0.0.1:0", time.Second, slog.Default(), "test", handler)
	server.httpServer.ReadTimeout = 50 * time.Millisecond
	live := httptest.NewUnstartedServer(server.httpServer.Handler)
	live.Config = server.httpServer
	live.Start()
	defer live.Close()
	client := live.Client()
	client.Timeout = 2 * time.Second
	response, err := client.Post(live.URL+"/wait", "application/json", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("completed-body wait status = %d, want 204", response.StatusCode)
	}
}
