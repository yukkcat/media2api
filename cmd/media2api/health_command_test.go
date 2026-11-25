package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestHealthURL(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"":              "http://127.0.0.1:8080/health/live",
		":8080":         "http://127.0.0.1:8080/health/live",
		"0.0.0.0:9000":  "http://127.0.0.1:9000/health/live",
		"[::]:9000":     "http://127.0.0.1:9000/health/live",
		"10.0.0.5:8081": "http://10.0.0.5:8081/health/live",
		"[::1]:8082":    "http://[::1]:8082/health/live",
	}
	for address, want := range cases {
		got, err := healthURL(address)
		if err != nil || got != want {
			t.Errorf("healthURL(%q) = %q, %v; want %q", address, got, err, want)
		}
	}
	if _, err := healthURL("not-an-address"); err == nil {
		t.Fatal("healthURL accepted an address without a port")
	}
}

func TestRunHealth(t *testing.T) {
	t.Parallel()

	var status atomic.Int32
	status.Store(http.StatusOK)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health/live" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer server.Close()
	_, port, _ := net.SplitHostPort(server.Listener.Addr().String())
	lookup := func(key string) (string, bool) {
		if key == "MEDIA2API_HTTP_ADDR" {
			return ":" + port, true
		}
		return "", false
	}

	var stderr bytes.Buffer
	if code := runCommand([]string{"health"}, lookup, &bytes.Buffer{}, &stderr); code != 0 {
		t.Fatalf("health exit = %d, stderr = %s", code, stderr.String())
	}
	status.Store(http.StatusServiceUnavailable)
	if code := runCommand([]string{"health"}, lookup, &bytes.Buffer{}, &stderr); code != 1 {
		t.Fatalf("health exit on 503 = %d, want 1", code)
	}
}
