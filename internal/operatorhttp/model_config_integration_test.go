package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/idgen"
)

// Keep the real HTTP and manager layers together: manager-only and HTTP-only
// tests cannot detect disagreement about where public IDs become raw IDs.
func TestModelConfigHTTPWithRealManagerCreatesRevision(t *testing.T) {
	t.Parallel()
	store := &modelConfigHTTPStore{}
	manager, err := controlplane.NewModelConfigManager(store, idgen.NewULIDGenerator(nil))
	if err != nil {
		t.Fatal(err)
	}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{ModelConfigManager: manager})
	publicPath := "/operator/v1/tenants/" + testOperatorTenant + "/public-models"
	response := performAuthorized(handler, http.MethodPost, publicPath, strings.NewReader(`{"public_id":"image-pro"}`))
	if response.Code != http.StatusCreated {
		t.Fatalf("create Public Model: status=%d body=%s", response.Code, response.Body.String())
	}
	var model struct {
		ID       string `json:"id"`
		TenantID string `json:"tenant_id"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &model); err != nil {
		t.Fatal(err)
	}
	if model.ID != "pm_"+store.public.ID || model.TenantID != testOperatorTenant {
		t.Fatalf("Public Model response IDs = %+v, stored = %+v", model, store.public)
	}
	if _, err := controlplane.EncodeID(store.public.ID, controlplane.IDPublicModel); err != nil {
		t.Fatalf("Public Model store received a non-raw ID: %v", err)
	}

	body := `{"scheduling_domain_id":"img:000","capabilities":{"media_kind":"image","operations":["generate"],"max_outputs":1,"max_inputs":0,"max_width":0,"max_height":0,"max_duration_seconds":0,"supports_mask":false,"allowed_aspect_ratios":[],"allowed_qualities":[],"allowed_provider_options":[]}}`
	response = performAuthorized(handler, http.MethodPost, publicPath+"/"+model.ID+"/revisions", strings.NewReader(body))
	if response.Code != http.StatusCreated {
		t.Fatalf("create Model Revision: status=%d body=%s", response.Code, response.Body.String())
	}
	var revision struct {
		ID            string `json:"id"`
		TenantID      string `json:"tenant_id"`
		PublicModelID string `json:"public_model_id"`
		Revision      int    `json:"revision"`
		Status        string `json:"status"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &revision); err != nil {
		t.Fatal(err)
	}
	if revision.ID != "mr_"+store.revision.ID || revision.TenantID != testOperatorTenant || revision.PublicModelID != model.ID || revision.Revision != 1 || revision.Status != "PUBLISHED" {
		t.Fatalf("Model Revision response = %+v, stored = %+v", revision, store.revision)
	}
	if store.revisionCalls != 1 || store.revision.PublicModelID != store.public.ID || store.revision.TenantID != store.public.TenantID {
		t.Fatalf("Model Revision did not retain raw parent identities: %+v, calls=%d", store.revision, store.revisionCalls)
	}
	if _, err := controlplane.EncodeID(store.revision.ID, controlplane.IDModelRevision); err != nil {
		t.Fatalf("Model Revision store received a non-raw ID: %v", err)
	}

	// The HTTP boundary must still reject another resource's prefix.
	response = performAuthorized(handler, http.MethodPost, publicPath+"/chn_"+store.public.ID+"/revisions", strings.NewReader(body))
	if response.Code != http.StatusBadRequest || store.revisionCalls != 1 {
		t.Fatalf("wrong resource ID: status=%d writes=%d body=%s", response.Code, store.revisionCalls, response.Body.String())
	}
}

type modelConfigHTTPStore struct {
	public        controlplane.PublicModelRecord
	revision      controlplane.ModelRevisionRecord
	revisionCalls int
}

func (store *modelConfigHTTPStore) CreatePublicModel(_ context.Context, request controlplane.PublicModelCreate, id string) (controlplane.PublicModelRecord, error) {
	store.public = controlplane.PublicModelRecord{ID: id, TenantID: request.TenantID, PublicID: request.PublicID, Status: request.Status}
	return store.public, nil
}

func (store *modelConfigHTTPStore) CreateModelRevision(_ context.Context, request controlplane.ModelRevisionCreate, id string) (controlplane.ModelRevisionRecord, error) {
	store.revisionCalls++
	store.revision = controlplane.ModelRevisionRecord{
		ID: id, TenantID: request.TenantID, PublicModelID: request.PublicModelID, Revision: 1, Status: request.Status,
		SchedulingDomainID: request.SchedulingDomainID, Capabilities: request.Capabilities,

		PartialOutputPolicy: request.PartialOutputPolicy,
	}
	return store.revision, nil
}

var _ controlplane.ModelConfigStore = (*modelConfigHTTPStore)(nil)
