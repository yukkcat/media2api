package controlplane

import (
	"context"
	"errors"
	"fmt"
)

var ErrChannelModelsUnavailable = errors.New("Channel model mappings are unavailable")
var ErrModelRoutingUnavailable = errors.New("Model routing projection is unavailable")

// ChannelModelRecord joins the currently selected published revision and this
// Channel's persisted route. It is not an upstream inventory or a health check;
// disabled Models and Routes remain visible so operators can inspect them.
type ChannelModelRecord struct {
	Model    PublicModelRecord
	Revision ModelRevisionRecord
	Route    RouteRecord
}

// ModelRoutingRecord is the bounded current routing projection used by the
// operator model page. It joins each Public Model with its active revision and
// all route candidates in one read, avoiding per-model revision/route calls.
// Models without an active revision remain visible with a nil Revision.
type ModelRoutingRecord struct {
	Model    PublicModelRecord
	Revision *ModelRevisionRecord
	Routes   []RouteRecord
}

type ModelRoutingRepository interface {
	ListModelRouting(context.Context, ListQuery) ([]ModelRoutingRecord, error)
}

type ModelRoutingCatalog struct{ repository ModelRoutingRepository }

func NewModelRoutingCatalog(repository ModelRoutingRepository) (*ModelRoutingCatalog, error) {
	if repository == nil {
		return nil, fmt.Errorf("Model routing repository is required")
	}
	return &ModelRoutingCatalog{repository: repository}, nil
}

// ListModelRouting accepts a tenant-scoped public model cursor ordered by
// Public Model identity. The repository returns one grouped row per model and
// may include one extra row for pagination.
func (catalog *ModelRoutingCatalog) ListModelRouting(ctx context.Context, request ScopedPageRequest) (Page[ModelRoutingRecord], error) {
	if catalog == nil || catalog.repository == nil {
		return Page[ModelRoutingRecord]{}, ErrModelRoutingUnavailable
	}
	tenant, limit, after, err := normalizeScopedPage(request, IDPublicModel)
	if err != nil {
		return Page[ModelRoutingRecord]{}, err
	}
	rows, err := catalog.repository.ListModelRouting(ctx, ListQuery{TenantID: tenant, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[ModelRoutingRecord]{}, err
	}
	previous := after
	for _, row := range rows {
		if row.Model.TenantID != tenant || row.Model.ID <= previous {
			return Page[ModelRoutingRecord]{}, fmt.Errorf("Model routing repository returned an invalid model scope or order")
		}
		if row.Revision != nil {
			if row.Revision.TenantID != tenant || row.Revision.PublicModelID != row.Model.ID || row.Model.ActiveRevisionID == nil || *row.Model.ActiveRevisionID != row.Revision.ID {
				return Page[ModelRoutingRecord]{}, fmt.Errorf("Model routing repository returned an inconsistent revision")
			}
			for _, route := range row.Routes {
				if route.TenantID != tenant || route.ModelRevisionID != row.Revision.ID {
					return Page[ModelRoutingRecord]{}, fmt.Errorf("Model routing repository returned an inconsistent route")
				}
			}
		} else if len(row.Routes) != 0 {
			return Page[ModelRoutingRecord]{}, fmt.Errorf("Model routing repository returned routes without a revision")
		}
		previous = row.Model.ID
	}
	return mapPage(rows, limit, func(row ModelRoutingRecord) (ModelRoutingRecord, string, error) {
		cursor, err := EncodeID(row.Model.ID, IDPublicModel)
		return row, cursor, err
	})
}

type ChannelModelsRepository interface {
	ListChannelModels(context.Context, ListQuery) ([]ChannelModelRecord, error)
}

type ChannelModelsCatalog struct{ repository ChannelModelsRepository }

func NewChannelModelsCatalog(repository ChannelModelsRepository) (*ChannelModelsCatalog, error) {
	if repository == nil {
		return nil, fmt.Errorf("Channel model repository is required")
	}
	return &ChannelModelsCatalog{repository: repository}, nil
}

// ListChannelModels accepts public IDs and returns raw records for the HTTP
// boundary to encode. The cursor is a Public Model ID, ordered ascending.
func (catalog *ChannelModelsCatalog) ListChannelModels(ctx context.Context, request ChildPageRequest) (Page[ChannelModelRecord], error) {
	if catalog == nil || catalog.repository == nil {
		return Page[ChannelModelRecord]{}, ErrChannelModelsUnavailable
	}
	tenant, channel, limit, after, err := normalizeChildPage(request, IDChannel, IDPublicModel)
	if err != nil {
		return Page[ChannelModelRecord]{}, err
	}
	rows, err := catalog.repository.ListChannelModels(ctx, ListQuery{TenantID: tenant, ParentID: channel, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[ChannelModelRecord]{}, err
	}
	previous := after
	for _, row := range rows {
		if row.Model.TenantID != tenant || row.Revision.TenantID != tenant || row.Route.TenantID != tenant || row.Route.ChannelID != channel {
			return Page[ChannelModelRecord]{}, fmt.Errorf("Channel model repository returned a record outside the requested scope")
		}
		if row.Model.ActiveRevisionID == nil || *row.Model.ActiveRevisionID != row.Revision.ID || row.Revision.PublicModelID != row.Model.ID || row.Route.ModelRevisionID != row.Revision.ID || row.Revision.Status != "PUBLISHED" {
			return Page[ChannelModelRecord]{}, fmt.Errorf("Channel model repository returned an inconsistent current mapping")
		}
		if row.Model.ID <= previous {
			return Page[ChannelModelRecord]{}, fmt.Errorf("Channel model repository returned unordered model identities")
		}
		previous = row.Model.ID
	}
	return mapPage(rows, limit, func(row ChannelModelRecord) (ChannelModelRecord, string, error) {
		cursor, err := EncodeID(row.Model.ID, IDPublicModel)
		return row, cursor, err
	})
}
