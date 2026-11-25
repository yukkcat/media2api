package operatorhttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type channelDeletionStub struct {
	providerWriteManagerStub
	calls   int
	request controlplane.ChannelDeletion
	err     error
}

func (s *channelDeletionStub) DeleteManagedChannel(_ context.Context, request controlplane.ChannelDeletion) error {
	s.calls++
	s.request = request
	return s.err
}

func TestChannelDeletionHTTPContract(t *testing.T) {
	s := &channelDeletionStub{}
	h := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: s})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel + "/delete"
	body := `{"expected_version":9007199254740993}`
	unauthorized := httptest.NewRecorder()
	h.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	if unauthorized.Code != 401 || s.calls != 0 {
		t.Fatalf("unauthorized: %d calls=%d", unauthorized.Code, s.calls)
	}
	r := performAuthorized(h, http.MethodPost, path, strings.NewReader(body))
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"deleted":true`) || s.request.ExpectedVersion != 9007199254740993 || s.request.TenantID != testOperatorTenant || s.request.ChannelID != testOperatorChannel {
		t.Fatalf("delete: %d %s %+v", r.Code, r.Body.String(), s.request)
	}
	for _, invalid := range []string{`{}`, `{"expected_version":0}`, `{"expected_version":"7"}`} {
		calls := s.calls
		r = performAuthorized(h, http.MethodPost, path, strings.NewReader(invalid))
		if r.Code != 400 || s.calls != calls {
			t.Fatalf("invalid body reached manager: %s %d", invalid, r.Code)
		}
	}
	for _, tc := range []struct {
		err    error
		status int
	}{{controlplane.ErrChannelNotFound, 404}, {controlplane.ErrChannelVersionConflict, 409}, {controlplane.ErrProviderConfigUnavailable, 503}} {
		s.err = tc.err
		r = performAuthorized(h, http.MethodPost, path, strings.NewReader(body))
		if r.Code != tc.status {
			t.Fatalf("%v: %d %s", tc.err, r.Code, r.Body.String())
		}
	}
}
