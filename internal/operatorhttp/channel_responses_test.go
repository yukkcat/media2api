package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/provider"
)

type responseRulesManagerStub struct {
	providerWriteManagerStub
	err   error
	calls int
}

func (s *responseRulesManagerStub) GetChannelResponseRules(context.Context, string, string) (controlplane.ChannelResponseRules, error) {
	s.calls++
	return controlplane.ChannelResponseRules{Version: 1, Rules: provider.ResponseRules{Mode: "plugin"}}, s.err
}
func (s *responseRulesManagerStub) SaveChannelResponseRules(_ context.Context, r controlplane.ChannelResponseRulesUpdate) (controlplane.ChannelResponseRules, error) {
	s.calls++
	if s.err != nil {
		return controlplane.ChannelResponseRules{}, s.err
	}
	if err := r.Rules.Validate(); err != nil {
		return controlplane.ChannelResponseRules{}, errors.Join(controlplane.ErrInvalidArgument, err)
	}
	return controlplane.ChannelResponseRules{Version: r.ExpectedVersion + 1, Rules: r.Rules}, nil
}
func TestChannelResponseRulesHTTP(t *testing.T) {
	s := &responseRulesManagerStub{}
	h := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ProviderConfigManager: s})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/channels/" + testOperatorChannel + "/response-rules"
	body := `{"expected_version":1,"rules":{"mode":"custom","success_codes":"200-299","failure_codes":"400-599"}}`
	for _, method := range []string{"GET", "PUT"} {
		out := httptest.NewRecorder()
		h.ServeHTTP(out, httptest.NewRequest(method, path, strings.NewReader(body)))
		if out.Code != 401 || s.calls != 0 {
			t.Fatal("unauthorized response rules access")
		}
	}
	for _, tc := range []struct {
		method, body string
		status       int
		err          error
	}{
		{"GET", "", 200, nil}, {"PUT", body, 200, nil},
		{"PUT", strings.Replace(body, "400-599", "200,400-599", 1), 400, nil},
		{"PUT", strings.Replace(body, "200-299", "600", 1), 400, nil},
		{"PUT", body, 409, controlplane.ErrChannelVersionConflict},
		{"GET", "", 404, controlplane.ErrChannelNotFound},
	} {
		s.err = tc.err
		out := performAuthorized(h, tc.method, path, strings.NewReader(tc.body))
		if out.Code != tc.status {
			t.Fatalf("%s got %d: %s", tc.method, out.Code, out.Body)
		}
	}
}

type statisticsCatalogStub struct {
	catalogStub
	calls int
	ids   []string
}

func (s *statisticsCatalogStub) GetChannelStatistics(_ context.Context, tenant string, ids []string, _ controlplane.StatisticsQuery) (controlplane.ChannelStatistics, error) {
	s.calls++
	s.ids = ids
	to := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	from := to.Add(-24 * time.Hour)
	buckets := make([]controlplane.ChannelStatisticBucket, 24)
	for i := range buckets {
		buckets[i] = controlplane.ChannelStatisticBucket{From: from.Add(time.Duration(i) * time.Hour), To: from.Add(time.Duration(i+1) * time.Hour)}
	}
	buckets[0].Failed, buckets[23].Succeeded = 2, 18
	return controlplane.ChannelStatistics{From: from, To: to, Data: []controlplane.ChannelStatistic{{ChannelID: ids[0], Succeeded: 18, Failed: 2, Buckets: buckets}}}, nil
}
func TestChannelStatisticsBatchHTTP(t *testing.T) {
	s := &statisticsCatalogStub{}
	h := newTestHandler(t, s, simulatorStub{}, Options{})
	path := "/operator/v1/tenants/" + testOperatorTenant + "/channels/statistics?channel_ids=" + testOperatorChannel + ",chn_01ARZ3NDEKTSV4RRFFQ69G5FB3"
	out := httptest.NewRecorder()
	h.ServeHTTP(out, httptest.NewRequest("GET", path, nil))
	if out.Code != 401 || s.calls != 0 {
		t.Fatal("unauthorized statistics access")
	}
	out = performAuthorized(h, "GET", path, nil)
	if out.Code != 200 || s.calls != 1 || len(s.ids) != 2 || !strings.Contains(out.Body.String(), `"succeeded":18`) || !strings.Contains(out.Body.String(), `"failed":2`) {
		t.Fatalf("batch response: %d %s ids=%v", out.Code, out.Body, s.ids)
	}
	var response controlplane.ChannelStatistics
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil || len(response.Data) != 1 || len(response.Data[0].Buckets) != 24 {
		t.Fatalf("missing hourly statistics: %s (%v)", out.Body, err)
	}
}
