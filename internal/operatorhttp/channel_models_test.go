package operatorhttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type channelModelsReaderStub func(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.ChannelModelRecord], error)

func (stub channelModelsReaderStub) ListChannelModels(ctx context.Context, r controlplane.ChildPageRequest) (controlplane.Page[controlplane.ChannelModelRecord], error) {
	return stub(ctx, r)
}

func TestListChannelModelsHTTPEncodesMappingAndCursor(t *testing.T) {
	const raw = "01ARZ3NDEKTSV4RRFFQ69G5FAX"
	const tenant = "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	const revision = "01ARZ3NDEKTSV4RRFFQ69G5FB0"
	active := revision
	reader := channelModelsReaderStub(func(_ context.Context, r controlplane.ChildPageRequest) (controlplane.Page[controlplane.ChannelModelRecord], error) {
		if r.TenantID != testOperatorTenant || r.ParentID != "chn_"+raw || r.Limit != 20 || r.After != "pm_"+raw {
			t.Fatalf("request=%+v", r)
		}
		return controlplane.Page[controlplane.ChannelModelRecord]{Data: []controlplane.ChannelModelRecord{{Model: controlplane.PublicModelRecord{ID: raw, TenantID: tenant, PublicID: "image-pro", ActiveRevisionID: &active}, Revision: controlplane.ModelRevisionRecord{ID: revision, TenantID: tenant, PublicModelID: raw}, Route: controlplane.RouteRecord{TenantID: tenant, ModelRevisionID: revision, ChannelID: raw, UpstreamModelID: "gpt-image-1"}}}, NextAfter: "pm_" + raw}, nil
	})
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelModels: reader})
	request := httptest.NewRequest(http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/chn_"+raw+"/models?limit=20&after=pm_"+raw, nil)
	request.Header.Set("Authorization", "Bearer "+testOperatorToken)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 200 {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	var body struct {
		Object string `json:"object"`
		Next   string `json:"next_after"`
		Data   []struct {
			Model struct {
				ID string `json:"id"`
			} `json:"model"`
			Route struct {
				Model string `json:"upstream_model_id"`
			} `json:"route"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Object != "list" || body.Next != "pm_"+raw || len(body.Data) != 1 || body.Data[0].Model.ID != "pm_"+raw || body.Data[0].Route.Model != "gpt-image-1" {
		t.Fatalf("body=%+v", body)
	}
}

func TestListChannelModelsHTTPErrors(t *testing.T) {
	for _, test := range []struct {
		name   string
		err    error
		status int
	}{{"invalid", controlplane.ErrInvalidArgument, 400}, {"missing", controlplane.ErrChannelNotFound, 404}, {"unavailable", controlplane.ErrChannelModelsUnavailable, 503}, {"unexpected", errors.New("database secret must not leak"), 500}} {
		t.Run(test.name, func(t *testing.T) {
			reader := channelModelsReaderStub(func(context.Context, controlplane.ChildPageRequest) (controlplane.Page[controlplane.ChannelModelRecord], error) {
				return controlplane.Page[controlplane.ChannelModelRecord]{}, test.err
			})
			handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ChannelModels: reader})
			request := httptest.NewRequest(http.MethodGet, "/operator/v1/tenants/"+testOperatorTenant+"/channels/chn_01ARZ3NDEKTSV4RRFFQ69G5FAX/models", nil)
			request.Header.Set("Authorization", "Bearer "+testOperatorToken)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}
