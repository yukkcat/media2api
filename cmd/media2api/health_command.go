package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const healthCommandTimeout = 3 * time.Second

// runHealth probes this process's own liveness endpoint so scratch-based
// images can declare a Compose/Docker healthcheck without a shell or curl.
// It deliberately skips full configuration loading: the probe only needs the
// listen address and must not fail because an unrelated setting is absent.
func runHealth(lookup func(string) (string, bool), stderr io.Writer) int {
	address, _ := lookup("MEDIA2API_HTTP_ADDR")
	target, err := healthURL(address)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "health: %v\n", err)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), healthCommandTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "health: %v\n", err)
		return 2
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "health: %v\n", err)
		return 1
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		_, _ = fmt.Fprintf(stderr, "health: %s returned %d\n", target, response.StatusCode)
		return 1
	}
	return 0
}

func healthURL(address string) (string, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		address = ":8080"
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return "", fmt.Errorf("invalid MEDIA2API_HTTP_ADDR %q: %w", address, err)
	}
	// A wildcard listener is reachable on loopback from inside the container.
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/health/live", nil
}
