package operatorhttp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	generated "github.com/yukkcat/media2api/internal/generated/operatorapi"
)

type settingsProxyStore struct {
	current controlplane.SystemSettingsRuntime
	last    *string
	calls   int
}

func (store *settingsProxyStore) GetSystemSettings(context.Context) (controlplane.SystemSettingsRuntime, error) {
	return store.current, nil
}

func (store *settingsProxyStore) SaveSystemSettings(_ context.Context, update controlplane.SystemSettingsUpdate) (controlplane.SystemSettingsRuntime, error) {
	store.calls++
	store.last = update.OutboundProxyURL
	if update.OutboundProxyURL != nil {
		store.current.OutboundProxyURL = *update.OutboundProxyURL
		store.current.OutboundProxyConfigured = *update.OutboundProxyURL != ""
	}
	store.current.ConfigVersion++
	return store.current, nil
}

func TestSystemSettingsProxyUpdatePreservesClearsAndReplaces(t *testing.T) {
	t.Parallel()
	store := &settingsProxyStore{current: controlplane.SystemSettingsRuntime{
		SystemSettings:   controlplane.SystemSettings{ConfigVersion: 1, StorageMode: "LOCAL", OutputSaveMode: "ON_DEMAND", OutboundProxyConfigured: true, UpdatedAt: time.Now()},
		OutboundProxyURL: "http://user:original-secret@proxy.example:8080",
	}}
	manager, err := controlplane.NewSystemSettingsManager(store)
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{SystemSettingsManager: manager})
	path := "/operator/v1/system-settings"
	for _, step := range []struct {
		name    string
		include bool
		value   string
		want    string
		status  int
	}{
		{name: "omitted", want: store.current.OutboundProxyURL, status: http.StatusOK},
		{name: "replace", include: true, value: " socks5h://user:replacement-secret@proxy.example:1080 ", want: "socks5h://user:replacement-secret@proxy.example:1080", status: http.StatusOK},
		{name: "clear", include: true, value: "", status: http.StatusOK},
		{name: "invalid", include: true, value: "file:///tmp/proxy", status: http.StatusBadRequest},
	} {
		t.Run(step.name, func(t *testing.T) {
			body := map[string]any{
				"config_version": store.current.ConfigVersion, "storage_mode": "LOCAL", "default_storage_profile_id": nil, "response_delivery_policy": "REQUEST",
				"default_output_format": "NONE", "upload_timeout_seconds": 60,
				"artifact_url_ttl_seconds": 900, "output_save_mode": "ON_DEMAND", "local_public_endpoint": "",
				"retry_enabled": true, "retry_status_codes": "429,500-503", "retry_max_retries": 2, "retry_route_preference": "OTHER_CHANNELS_FIRST",
				"cooldown_enabled": true, "cooldown_status_codes": "429", "cooldown_seconds": 0,
			}
			if step.include {
				body["outbound_proxy_url"] = step.value
			}
			payload, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			before := store.calls
			response := performAuthorized(handler, http.MethodPut, path, bytes.NewReader(payload))
			if response.Code != step.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if step.status != http.StatusOK {
				if store.calls != before {
					t.Fatal("invalid proxy reached store")
				}
				return
			}
			if store.current.OutboundProxyURL != step.want {
				t.Fatal("proxy update did not preserve expected value")
			}
			if (store.last != nil) != step.include {
				t.Fatal("omitted and empty proxy fields were conflated")
			}
			for _, result := range []string{response.Body.String(), performAuthorized(handler, http.MethodGet, path, nil).Body.String()} {
				if strings.Contains(result, "original-secret") || strings.Contains(result, "replacement-secret") || strings.Contains(result, "outbound_proxy_url") {
					t.Fatal("proxy URL leaked in settings response")
				}
				var settings map[string]any
				if err := json.Unmarshal([]byte(result), &settings); err != nil {
					t.Fatal(err)
				}
				if settings["outbound_proxy_configured"] != (step.want != "") {
					t.Fatal("configured flag does not reflect saved proxy")
				}
				if settings["outbound_proxy_display"] != controlplane.ProxyURLForDisplay(step.want) {
					t.Fatalf("proxy display = %v, want %q", settings["outbound_proxy_display"], controlplane.ProxyURLForDisplay(step.want))
				}
			}
		})
	}
}

func TestSystemSettingsDTOUsesUnifiedStorageContract(t *testing.T) {
	t.Parallel()
	value := controlplane.SystemSettingsRuntime{SystemSettings: controlplane.SystemSettings{
		StorageMode:    controlplane.StorageModeProfile,
		OutputSaveMode: "MANAGED", OutputRetentionHours: 24,
		StorageProfiles: []controlplane.StorageProfile{{
			ID: "cloud", Name: "Cloud", Provider: "R2", InUse: true,
		}},
	}}
	dto := systemSettingsDTO(value)
	if dto.OutputSaveMode != generated.SystemSettingsOutputSaveModeMANAGED || dto.OutputRetentionHours != 24 {
		t.Fatal("managed output settings were not projected")
	}
	if len(dto.StorageProfiles) != 1 || dto.StorageProfiles[0].Provider != generated.StorageProfileProviderS3 {
		t.Fatalf("storage profile was not projected as S3: %+v", dto.StorageProfiles)
	}
	if dto.StorageProfiles[0].InUse == nil || !*dto.StorageProfiles[0].InUse {
		t.Fatal("in_use state was not projected")
	}
}

func TestStorageProfileTestEndpoint(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		found bool
		err   error
		want  int
	}{
		{name: "success", found: true, want: http.StatusOK},
		{name: "missing", want: http.StatusNotFound},
		{name: "failure", found: true, err: errors.New("private detail"), want: http.StatusBadGateway},
		{name: "timeout", found: true, err: context.DeadlineExceeded, want: http.StatusGatewayTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{StorageProfileTester: StorageProfileTesterFunc(func(context.Context, string) (bool, error) {
				return tc.found, tc.err
			})})
			response := performAuthorized(handler, http.MethodPost, "/operator/v1/system-settings/storage-profiles/cloud/test", nil)
			if response.Code != tc.want {
				t.Fatalf("status=%d body=%s, want %d", response.Code, response.Body.String(), tc.want)
			}
			if strings.Contains(response.Body.String(), "private detail") {
				t.Fatal("storage error leaked in response")
			}
		})
	}
}
