package operatorhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type templateCatalogStub struct{ calls int }

func (s *templateCatalogStub) ListTemplates(_ context.Context, q controlplane.TemplateListQuery) (controlplane.TemplatePage, error) {
	s.calls++
	if q.Kind != "provider" || q.Status != "PUBLISHED" || q.Limit != 2 || q.After != "a" {
		return controlplane.TemplatePage{}, controlplane.ErrInvalidArgument
	}
	return controlplane.TemplatePage{Data: []controlplane.TemplateRecord{}, NextAfter: "b"}, nil
}
func (s *templateCatalogStub) GetTemplate(_ context.Context, kind, revision string) (controlplane.TemplateRecord, error) {
	s.calls++
	if revision == "missing" {
		return controlplane.TemplateRecord{}, controlplane.ErrTemplateNotFound
	}
	v := int64(9007199254740993)
	return controlplane.TemplateRecord{Kind: kind, Revision: revision, Protocol: "CUSTOM", AdapterRevision: "custom-json/v1", Status: "DRAFT", DraftVersion: &v, Checksum: strings.Repeat("a", 64), Definition: json.RawMessage(`{"revision":"sample","literal":9007199254740993}`), CreatedAt: time.Now(), UpdatedAt: time.Now()}, nil
}
func TestTemplateCatalogAuthenticatedReads(t *testing.T) {
	stub := &templateCatalogStub{}
	handler := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{TemplateCatalog: stub})
	for _, path := range []string{"/operator/v1/protocol-templates?kind=provider", "/operator/v1/protocol-templates/provider/sample"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 401 || stub.calls != 0 {
			t.Fatalf("authentication did not precede reads: %d calls=%d", w.Code, stub.calls)
		}
	}
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/operator/v1/protocol-templates?kind=provider&status=PUBLISHED&limit=2&after=a", 200},
		{"/operator/v1/protocol-templates?kind=invalid", 400},
		{"/operator/v1/protocol-templates?kind=provider&limit=101", 400},
		{"/operator/v1/protocol-templates/provider/missing", 404},
		{"/operator/v1/protocol-templates/provider/sample", 200},
	} {
		w := performAuthorized(handler, http.MethodGet, tc.path, nil)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body)
		}
		if strings.HasSuffix(tc.path, "/sample") && (!strings.Contains(w.Body.String(), `"literal":9007199254740993`) || !strings.Contains(w.Body.String(), `"draft_version":9007199254740993`)) {
			t.Fatalf("lost exact JSON numbers: %s", w.Body)
		}
	}
	unavailable := newTestHandler(t, catalogStub{}, simulatorStub{}, Options{})
	for _, path := range []string{"/operator/v1/protocol-templates?kind=client", "/operator/v1/protocol-templates/client/sample"} {
		if w := performAuthorized(unavailable, http.MethodGet, path, nil); w.Code != 503 {
			t.Fatalf("unconfigured catalog=%d", w.Code)
		}
	}
}
