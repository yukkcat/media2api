package app

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type proxySettingsStore struct {
	value controlplane.SystemSettingsRuntime
	err   error
}

func (s *proxySettingsStore) GetSystemSettings(context.Context) (controlplane.SystemSettingsRuntime, error) {
	return s.value, s.err
}
func (s *proxySettingsStore) SaveSystemSettings(context.Context, controlplane.SystemSettingsUpdate) (controlplane.SystemSettingsRuntime, error) {
	return s.value, s.err
}

func TestOutboundProxyRuntimeRejectsUnavailableConfiguredSecret(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://fallback.example:8080")
	settings := controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{OutboundProxyConfigured: true}}
	request, _ := http.NewRequest("GET", "http://catalog.example/models", nil)
	for _, app := range []*Application{{runtimeSettings: &settings}, {systemSettingsStore: &proxySettingsStore{value: settings}}} {
		route, err := app.outboundEgress().Select(request)
		if err == nil || route.ProxyURL != nil {
			t.Fatalf("unavailable proxy secret silently changed outlet: route=%+v err=%v", route, err)
		}
	}
}
func TestOutboundProxyRuntimeReloadsStoreAndPropagatesErrors(t *testing.T) {
	store := &proxySettingsStore{}
	app := &Application{systemSettingsStore: store}
	factory := app.outboundEgress()
	request, _ := http.NewRequest("GET", "https://catalog.example/models", nil)
	for _, raw := range []string{"http://127.0.0.1:1080", "http://127.0.0.1:2080"} {
		store.value.OutboundProxyURL = raw
		store.value.OutboundProxyConfigured = true
		route, err := factory.Select(request)
		if err != nil || route.ProxyURL == nil || route.ProxyURL.String() != raw {
			t.Fatalf("settings reload=%+v err=%v", route, err)
		}
	}
	store.err = errors.New("store unavailable")
	if route, err := factory.Select(request); err == nil || route.ProxyURL != nil {
		t.Fatal("store failure did not stop selection")
	}
}
