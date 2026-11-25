package operatorhttp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type selectionManagerStub func(context.Context, controlplane.ChannelModelSelection) (controlplane.ChannelRecord, error)

func (stub selectionManagerStub) SaveChannelModelSelection(ctx context.Context, r controlplane.ChannelModelSelection) (controlplane.ChannelRecord, error) {
	return stub(ctx, r)
}

func TestChannelModelSelectionHTTPAuthorizationAndErrors(t *testing.T) {
	const channelID = "chn_01ARZ3NDEKTSV4RRFFQ69G5FAX"
	const body = `{"expected_version":1,"add":["gpt-image-1"],"remove_revision_ids":[]}`
	for _, tc := range []struct {
		name   string
		token  string
		err    error
		status int
	}{
		{"unauthorized", "", nil, 401}, {"saved", testOperatorToken, nil, 200}, {"invalid", testOperatorToken, controlplane.ErrInvalidArgument, 400}, {"missing", testOperatorToken, controlplane.ErrChannelNotFound, 404}, {"conflict", testOperatorToken, controlplane.ErrChannelVersionConflict, 409}, {"private failure", testOperatorToken, errors.New("database-password-secret"), 500},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			manager := selectionManagerStub(func(_ context.Context, r controlplane.ChannelModelSelection) (controlplane.ChannelRecord, error) {
				calls++
				if r.TenantID != testOperatorTenant || r.ChannelID != channelID || len(r.Add) != 1 || r.Add[0] != "gpt-image-1" || r.ExpectedVersion != 1 {
					t.Fatalf("request=%+v", r)
				}
				return controlplane.ChannelRecord{ID: strings.TrimPrefix(channelID, "chn_"), TenantID: strings.TrimPrefix(testOperatorTenant, "ten_"), Name: "channel", Protocol: "OPENAI", AdapterRevision: "openai-images-v1", Status: "ACTIVE", ConfigVersion: 2, MaxRemoteOperations: 10, CreatedAt: time.Now(), UpdatedAt: time.Now()}, tc.err
			})
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelModelSelection: manager})
			r := httptest.NewRequest(http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+channelID+"/model-selections", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.status || strings.Contains(w.Body.String(), "database-password-secret") {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if tc.status == 401 && calls != 0 {
				t.Fatal("unauthorized writer reached manager")
			}
		})
	}
}

func TestChannelModelSelectionHTTPPassesExplicitMappings(t *testing.T) {
	const channelID = "chn_01ARZ3NDEKTSV4RRFFQ69G5FAX"
	const revisionID = "mr_01ARZ3NDEKTSV4RRFFQ69G5FAZ"
	priority, weight := 0, 3
	calls := 0
	manager := selectionManagerStub(func(_ context.Context, request controlplane.ChannelModelSelection) (controlplane.ChannelRecord, error) {
		calls++
		mapping := request.Mappings[0]
		if request.TenantID != testOperatorTenant || request.ChannelID != channelID || len(request.Mappings) != 1 || mapping.PublicID != "studio-image" || mapping.UpstreamModelID != "vendor/image-v2" || mapping.ExpectedRevisionID != revisionID || mapping.Priority == nil || *mapping.Priority != priority || mapping.Weight == nil || *mapping.Weight != weight {
			t.Fatalf("request=%+v", request)
		}
		return controlplane.ChannelRecord{}, controlplane.ErrRouteConflict
	})
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelModelSelection: manager})
	r := httptest.NewRequest(http.MethodPost, "/operator/v1/tenants/"+testOperatorTenant+"/channels/"+channelID+"/model-selections", strings.NewReader(`{"expected_version":1,"add":[],"mappings":[{"public_id":"studio-image","upstream_model_id":"vendor/image-v2","expected_revision_id":"`+revisionID+`","priority":0,"weight":3}],"remove_revision_ids":[]}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+testOperatorToken)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if calls != 1 || w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "selection_conflict") {
		t.Fatalf("calls=%d status=%d body=%s", calls, w.Code, w.Body.String())
	}
}
