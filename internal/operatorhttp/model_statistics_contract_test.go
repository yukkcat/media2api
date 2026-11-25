package operatorhttp

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yukkcat/media2api/internal/controlplane"
)

type modelStatisticsContractCatalog struct {
	catalogStub
	tenantID string
	modelIDs []string
}

func (catalog *modelStatisticsContractCatalog) GetModelStatistics(_ context.Context, tenantID string, modelIDs []string, _ controlplane.StatisticsQuery) (controlplane.ModelStatistics, error) {
	catalog.tenantID = tenantID
	catalog.modelIDs = append([]string(nil), modelIDs...)
	from := time.Date(2026, time.October, 20, 0, 0, 0, 0, time.UTC)
	return controlplane.ModelStatistics{From: from, To: from.Add(24 * time.Hour), Data: []controlplane.ModelStatistic{}}, nil
}

func TestHandlerAcceptsCommaSeparatedModelStatisticsIDs(t *testing.T) {
	t.Parallel()

	ids := []string{"pm_01ARZ3NDEKTSV4RRFFQ69G5FB0", "pm_01ARZ3NDEKTSV4RRFFQ69G5FB1"}
	catalog := &modelStatisticsContractCatalog{}
	handler := newTestHandler(t, catalog, simulatorStub{}, Options{})
	target := "/operator/v1/tenants/" + testOperatorTenant + "/models/statistics?model_ids=" + strings.Join(ids, ",")
	response := performAuthorized(handler, http.MethodGet, target, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if catalog.tenantID != testOperatorTenant || !reflect.DeepEqual(catalog.modelIDs, ids) {
		t.Fatalf("statistics scope = tenant %q, model IDs %v", catalog.tenantID, catalog.modelIDs)
	}
}
