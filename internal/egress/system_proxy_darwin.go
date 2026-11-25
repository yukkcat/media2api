package egress

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

const systemProxyCacheTTL = 3 * time.Second

var systemProxyCache struct {
	sync.Mutex
	loaded time.Time
	values map[string]string
	err    error
}

func systemProxyFor(ctx context.Context, target *url.URL) (*url.URL, error) {
	if target == nil {
		return nil, nil
	}
	values, err := readSystemProxy(ctx)
	if err != nil {
		return nil, err
	}
	if enabled, _ := strconv.Atoi(values["ProxyAutoConfigEnable"]); enabled == 1 {
		return nil, fmt.Errorf("macOS automatic proxy configuration (PAC) is not supported")
	}
	scheme := strings.ToLower(target.Scheme)
	proxyKeys := []string{"SOCKS"}
	if scheme == "https" {
		proxyKeys = append([]string{"HTTPS", "HTTP"}, proxyKeys...)
	} else {
		proxyKeys = append([]string{"HTTP"}, proxyKeys...)
	}
	for _, prefix := range proxyKeys {
		enabled, _ := strconv.Atoi(values[prefix+"Enable"])
		if enabled != 1 {
			continue
		}
		host := strings.TrimSpace(values[prefix+"Proxy"])
		port, portErr := strconv.Atoi(values[prefix+"Port"])
		if host == "" || portErr != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("macOS %s proxy settings are incomplete", strings.ToLower(prefix))
		}
		scheme := "http"
		if prefix == "SOCKS" {
			scheme = "socks5h"
		}
		return ParseProxyURL(scheme + "://" + net.JoinHostPort(host, strconv.Itoa(port)))
	}
	return nil, nil
}

func readSystemProxy(ctx context.Context) (map[string]string, error) {
	systemProxyCache.Lock()
	defer systemProxyCache.Unlock()
	if time.Since(systemProxyCache.loaded) < systemProxyCacheTTL {
		return systemProxyCache.values, systemProxyCache.err
	}
	commandContext, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandContext, "/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		systemProxyCache.loaded = time.Now()
		systemProxyCache.values = nil
		systemProxyCache.err = fmt.Errorf("read macOS system proxy settings: %w", err)
		return nil, systemProxyCache.err
	}
	values := make(map[string]string)
	for _, line := range strings.Split(string(output), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	systemProxyCache.loaded = time.Now()
	systemProxyCache.values = values
	systemProxyCache.err = nil
	return values, nil
}
