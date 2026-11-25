package operatorhttp

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
)

type rulesManagerStub struct {
	providerWriteManagerStub
	saveErr error
	calls   int
}

func (s *rulesManagerStub) GetChannelImageRules(_ context.Context, tenant, channel string) (controlplane.ChannelImageRules, error) {
	s.calls++
	return controlplane.ChannelImageRules{Version: 0, Rules: []media.ImageRule{}}, nil
}
func (s *rulesManagerStub) SaveChannelImageRules(_ context.Context, r controlplane.ChannelImageRulesUpdate) (controlplane.ChannelImageRules, error) {
	s.calls++
	if s.saveErr != nil {
		return controlplane.ChannelImageRules{}, s.saveErr
	}
	if err := media.ValidateImageRules(r.Rules); err != nil {
		return controlplane.ChannelImageRules{}, errors.Join(controlplane.ErrInvalidArgument, err)
	}
	return controlplane.ChannelImageRules{Version: 1, Rules: r.Rules}, nil
}
func TestChannelImageRulesHTTPAuthorizationValidationAndConflict(t *testing.T) {
	manager := &rulesManagerStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: manager})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel + "/image-rules"
	body := `{"expected_version":0,"rules":[{"action":"remove","path":"output.background"}]}`
	for _, method := range []string{"GET", "PUT"} {
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, httptest.NewRequest(method, path, strings.NewReader(body)))
		if out.Code != 401 || manager.calls != 0 {
			t.Fatal("unauthorized rules access")
		}
	}
	for _, tc := range []struct {
		method, body string
		code         int
		err          error
	}{
		{"GET", "", 200, nil}, {"PUT", body, 200, nil},
		{"PUT", strings.Replace(body, "output.background", "output.count", 1), 400, nil},
		{"PUT", strings.Replace(body, `"action":"remove"`, `"action":"set","value":null`, 1), 400, nil},
		{"PUT", body, 409, controlplane.ErrChannelVersionConflict},
		{"GET", "", 200, nil},
	} {
		manager.saveErr = tc.err
		out := performAuthorized(handler, tc.method, path, strings.NewReader(tc.body))
		if out.Code != tc.code {
			t.Fatalf("%s: %d %s", tc.method, out.Code, out.Body)
		}
	}
}
