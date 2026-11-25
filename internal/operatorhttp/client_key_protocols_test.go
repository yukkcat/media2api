package operatorhttp

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type keyProtocolManager struct {
	clientKeyWriteManagerStub
	update func(controlplane.ClientKeyPolicyUpdate) (controlplane.ClientKeyRecord, error)
}

func (m keyProtocolManager) SetClientKeyPolicy(_ context.Context, r controlplane.ClientKeyPolicyUpdate) (controlplane.ClientKeyRecord, error) {
	return m.update(r)
}

func TestKeyProtocolHTTPUsesVersionedCommandAndSafeMetadata(t *testing.T) {
	for _, failure := range []error{nil, controlplane.ErrClientKeyVersionConflict, controlplane.ErrInvalidArgument, controlplane.ErrClientKeyConfigUnavailable} {
		calls := 0
		manager := keyProtocolManager{update: func(r controlplane.ClientKeyPolicyUpdate) (controlplane.ClientKeyRecord, error) {
			calls++
			if r.TenantID != "01ARZ3NDEKTSV4RRFFQ69G5FAV" || r.ClientKeyID != "01ARZ3NDEKTSV4RRFFQ69G5FB1" || r.ExpectedVersion != 9007199254740993 || r.ProtocolMode != "SELECTED" || strings.Join(r.AllowedProtocols, ",") != "OPENAI,GEMINI" || r.Actor != defaultOperatorActor {
				t.Fatalf("bad command: %+v", r)
			}
			now := time.Now()
			return controlplane.ClientKeyRecord{ID: r.ClientKeyID, TenantID: r.TenantID, KeyPrefix: "test", Status: "ACTIVE", ConfigVersion: r.ExpectedVersion + 1, ProtocolMode: r.ProtocolMode, AllowedProtocols: r.AllowedProtocols, CreatedAt: now, UpdatedAt: now}, failure
		}}
		h := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ClientKeyConfigManager: manager})
		response := performAuthorized(h, http.MethodPatch, "/operator/v1/tenants/ten_01ARZ3NDEKTSV4RRFFQ69G5FAV/client-keys/ck_01ARZ3NDEKTSV4RRFFQ69G5FB1/policy", strings.NewReader(`{"protocol_mode":"SELECTED","allowed_protocols":["OPENAI","GEMINI"],"allowed_public_model_ids":["pm_01ARZ3NDEKTSV4RRFFQ69G5FB2"],"expected_version":9007199254740993}`))
		want := 200
		switch {
		case errors.Is(failure, controlplane.ErrClientKeyVersionConflict):
			want = 409
		case errors.Is(failure, controlplane.ErrInvalidArgument):
			want = 400
		case failure != nil:
			want = 503
		}
		if calls != 1 || response.Code != want {
			t.Fatalf("status %d want %d: %s", response.Code, want, response.Body.String())
		}
		if failure == nil && (!strings.Contains(response.Body.String(), `"allowed_protocols":["OPENAI","GEMINI"]`) || !strings.Contains(response.Body.String(), `"config_version":9007199254740994`) || strings.Contains(response.Body.String(), "secret")) {
			t.Fatalf("bad response: %s", response.Body.String())
		}
	}
}
