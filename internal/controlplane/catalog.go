package controlplane

import (
	"context"
	"fmt"
	"strings"
)

type Catalog struct {
	repository CatalogRepository
}

func NewCatalog(repository CatalogRepository) (*Catalog, error) {
	if repository == nil {
		return nil, fmt.Errorf("Control Plane Catalog Repository is required")
	}
	return &Catalog{repository: repository}, nil
}

func (catalog *Catalog) ListTenants(ctx context.Context, request PageRequest) (Page[Tenant], error) {
	limit, after, err := normalizePage(request, IDTenant)
	if err != nil {
		return Page[Tenant]{}, err
	}
	rows, err := catalog.repository.ListTenants(ctx, ListQuery{AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[Tenant]{}, err
	}
	return mapPage(rows, limit, func(row TenantRecord) (Tenant, string, error) {
		id, err := EncodeID(row.ID, IDTenant)
		return Tenant{ID: id, Name: row.Name, Status: row.Status, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, id, err
	})
}

func (catalog *Catalog) ListClientKeys(ctx context.Context, request ScopedPageRequest) (Page[ClientKey], error) {
	tenant, limit, after, err := normalizeScopedPage(request, IDClientKey)
	if err != nil {
		return Page[ClientKey]{}, err
	}
	rows, err := catalog.repository.ListClientKeys(ctx, ListQuery{TenantID: tenant, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[ClientKey]{}, err
	}
	return mapPage(rows, limit, func(row ClientKeyRecord) (ClientKey, string, error) {
		id, tenantID, err := encodeOwnedIDs(row.ID, IDClientKey, row.TenantID, tenant)
		if err != nil {
			return ClientKey{}, "", err
		}
		return ClientKey{
			ID: id, TenantID: tenantID, KeyPrefix: row.KeyPrefix,
			Status: row.Status, ConfigVersion: row.ConfigVersion,

			ProtocolMode: row.ProtocolMode, AllowedProtocols: append([]string{}, row.AllowedProtocols...),
			AllowedModels: append([]string(nil), row.AllowedModels...),
			CreatedAt:     row.CreatedAt, UpdatedAt: row.UpdatedAt, LastUsedAt: row.LastUsedAt,
		}, id, nil
	})
}

func (catalog *Catalog) ListPublicModels(ctx context.Context, request ScopedPageRequest) (Page[PublicModel], error) {
	tenant, limit, after, err := normalizeScopedPage(request, IDPublicModel)
	if err != nil {
		return Page[PublicModel]{}, err
	}
	rows, err := catalog.repository.ListPublicModels(ctx, ListQuery{TenantID: tenant, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[PublicModel]{}, err
	}
	return mapPage(rows, limit, func(row PublicModelRecord) (PublicModel, string, error) {
		id, tenantID, err := encodeOwnedIDs(row.ID, IDPublicModel, row.TenantID, tenant)
		if err != nil {
			return PublicModel{}, "", err
		}
		active, err := encodeOptionalID(row.ActiveRevisionID, IDModelRevision)
		if err != nil {
			return PublicModel{}, "", err
		}
		return PublicModel{ID: id, TenantID: tenantID, PublicID: row.PublicID, Status: row.Status, ActiveRevisionID: active, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, id, nil
	})
}

func (catalog *Catalog) ListModelRevisions(ctx context.Context, request ChildPageRequest) (Page[ModelRevision], error) {
	tenant, parent, limit, after, err := normalizeChildPage(request, IDPublicModel, IDModelRevision)
	if err != nil {
		return Page[ModelRevision]{}, err
	}
	rows, err := catalog.repository.ListModelRevisions(ctx, ListQuery{TenantID: tenant, ParentID: parent, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[ModelRevision]{}, err
	}
	return mapPage(rows, limit, func(row ModelRevisionRecord) (ModelRevision, string, error) {
		id, tenantID, err := encodeOwnedIDs(row.ID, IDModelRevision, row.TenantID, tenant)
		if err != nil {
			return ModelRevision{}, "", err
		}
		publicModelID, err := EncodeID(row.PublicModelID, IDPublicModel)
		if err != nil || row.PublicModelID != parent {
			return ModelRevision{}, "", fmt.Errorf("Catalog Repository returned a Model Revision outside the requested Public Model")
		}
		return ModelRevision{
			ID: id, TenantID: tenantID, PublicModelID: publicModelID, Revision: row.Revision, Status: row.Status,
			SchedulingDomainID: row.SchedulingDomainID, Capabilities: row.Capabilities,

			PartialOutputPolicy: row.PartialOutputPolicy,
			CreatedAt:           row.CreatedAt,
		}, id, nil
	})
}

func (catalog *Catalog) ListChannels(ctx context.Context, request ScopedPageRequest) (Page[Channel], error) {
	tenant, limit, after, err := normalizeScopedPage(request, IDChannel)
	if err != nil {
		return Page[Channel]{}, err
	}
	protocol := strings.ToUpper(strings.TrimSpace(request.Protocol))
	if protocol != "" && protocol != "FAKE" && protocol != "OPENAI" && protocol != "MEDIA2API" && protocol != "GEMINI" && protocol != "CUSTOM" {
		return Page[Channel]{}, fmt.Errorf("%w: unsupported Channel protocol filter", ErrInvalidArgument)
	}
	if request.AdapterRevision != "" && !validPluginCatalogText(request.AdapterRevision, 256) {
		return Page[Channel]{}, fmt.Errorf("%w: invalid Channel adapter_revision filter", ErrInvalidArgument)
	}
	rows, err := catalog.repository.ListChannels(ctx, ListQuery{TenantID: tenant, AfterID: after, Limit: limit + 1, AdapterRevision: request.AdapterRevision, Protocol: protocol})
	if err != nil {
		return Page[Channel]{}, err
	}
	page, err := mapPage(rows, limit, func(row ChannelRecord) (Channel, string, error) {
		id, tenantID, err := encodeOwnedIDs(row.ID, IDChannel, row.TenantID, tenant)
		if err != nil {
			return Channel{}, "", err
		}
		return Channel{ID: id, TenantID: tenantID, Name: row.Name, Protocol: row.Protocol, AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision, PluginID: row.PluginID, PluginVersion: row.PluginVersion, BaseURL: row.BaseURL, Status: row.Status, ConfigVersion: row.ConfigVersion, Priority: row.Priority, Weight: row.Weight, MaxRemoteOperations: row.MaxRemoteOperations, ModelCount: &row.ModelCount, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, id, nil
	})
	if err != nil {
		return Page[Channel]{}, err
	}
	if len(rows) > 0 {
		page.TotalCount = rows[0].TotalCount
	}
	return page, nil
}

func (catalog *Catalog) ListCredentials(ctx context.Context, request ChildPageRequest) (Page[Credential], error) {
	tenant, parent, limit, after, err := normalizeChildPage(request, IDChannel, IDCredential)
	if err != nil {
		return Page[Credential]{}, err
	}
	rows, err := catalog.repository.ListCredentials(ctx, ListQuery{TenantID: tenant, ParentID: parent, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[Credential]{}, err
	}
	return mapPage(rows, limit, func(row CredentialRecord) (Credential, string, error) {
		id, tenantID, err := encodeOwnedIDs(row.ID, IDCredential, row.TenantID, tenant)
		if err != nil {
			return Credential{}, "", err
		}
		channelID, err := EncodeID(row.ChannelID, IDChannel)
		if err != nil || row.ChannelID != parent {
			return Credential{}, "", fmt.Errorf("Catalog Repository returned a Credential outside the requested Channel")
		}
		return Credential{ID: id, TenantID: tenantID, ChannelID: channelID, Name: row.Name, SecretConfigured: row.SecretConfigured, KeyVersion: row.KeyVersion, Status: row.Status, ConfigVersion: row.ConfigVersion, Priority: row.Priority, Weight: row.Weight, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, id, nil
	})
}

func (catalog *Catalog) ListRoutes(ctx context.Context, request ChildPageRequest) (Page[Route], error) {
	tenant, parent, limit, after, err := normalizeChildPage(request, IDModelRevision, IDChannel)
	if err != nil {
		return Page[Route]{}, err
	}
	rows, err := catalog.repository.ListRoutes(ctx, ListQuery{TenantID: tenant, ParentID: parent, AfterID: after, Limit: limit + 1})
	if err != nil {
		return Page[Route]{}, err
	}
	return mapPage(rows, limit, func(row RouteRecord) (Route, string, error) {
		tenantID, err := EncodeID(row.TenantID, IDTenant)
		if err != nil || row.TenantID != tenant {
			return Route{}, "", fmt.Errorf("Catalog Repository returned a Route outside the requested Tenant")
		}
		modelRevisionID, err := EncodeID(row.ModelRevisionID, IDModelRevision)
		if err != nil || row.ModelRevisionID != parent {
			return Route{}, "", fmt.Errorf("Catalog Repository returned a Route outside the requested Model Revision")
		}
		channelID, err := EncodeID(row.ChannelID, IDChannel)
		if err != nil {
			return Route{}, "", err
		}
		return Route{
			TenantID: tenantID, ModelRevisionID: modelRevisionID, ChannelID: channelID,
			Priority: row.Priority, Weight: row.Weight, UpstreamModelID: row.UpstreamModelID,
			AdapterRevision: row.AdapterRevision, TemplateRevision: row.TemplateRevision,

			Status: row.Status, CreatedAt: row.CreatedAt,
		}, channelID, nil
	})
}

func (catalog *Catalog) ListUsageLogs(ctx context.Context, request UsageLogPageRequest) (Page[UsageLog], error) {
	repository, ok := catalog.repository.(UsageLogRepository)
	if !ok {
		return Page[UsageLog]{}, fmt.Errorf("usage log repository is not configured")
	}
	tenant, limit, after, err := normalizeScopedPage(request.ScopedPageRequest, IDJob)
	if err != nil {
		return Page[UsageLog]{}, err
	}
	query, err := normalizeUsageFilters(request)
	if err != nil {
		return Page[UsageLog]{}, err
	}
	query.ListQuery = ListQuery{TenantID: tenant, AfterID: after, Limit: limit + 1}
	rows, err := repository.ListUsageLogs(ctx, query)
	if err != nil {
		return Page[UsageLog]{}, err
	}
	page, err := mapPage(rows, limit, func(row UsageLogRecord) (UsageLog, string, error) {
		value, err := usageLogFromRecord(row, tenant)
		return value, value.ID, err
	})
	if err != nil || !request.IncludeArtifacts || len(page.Data) == 0 {
		return page, err
	}
	artifactRepository, ok := repository.(UsageArtifactListRepository)
	if !ok {
		return Page[UsageLog]{}, fmt.Errorf("usage artifact list repository is not configured")
	}
	jobIDs := make([]string, 0, len(page.Data))
	for _, row := range rows[:len(page.Data)] {
		jobIDs = append(jobIDs, row.ID)
	}
	artifactsByJob, err := artifactRepository.ListUsageArtifacts(ctx, tenant, jobIDs, request.ManagedImagesOnly)
	if err != nil {
		return Page[UsageLog]{}, err
	}
	var directJobIDs []string
	for index := range page.Data {
		rawArtifacts := artifactsByJob[jobIDs[index]]
		encoded, encodeErr := encodeUsageArtifacts(rawArtifacts)
		if encodeErr != nil {
			return Page[UsageLog]{}, encodeErr
		}
		page.Data[index].Artifacts = encoded
		if !request.ManagedImagesOnly && page.Data[index].Status == "SUCCEEDED" && len(encoded) == 0 {
			directJobIDs = append(directJobIDs, jobIDs[index])
		}
	}
	if len(directJobIDs) > 0 {
		if previewRepository, hasPreview := repository.(UsagePreviewURLListRepository); hasPreview {
			previewByJob, previewErr := previewRepository.ListUsagePreviewURLs(ctx, tenant, directJobIDs)
			if previewErr != nil {
				return Page[UsageLog]{}, previewErr
			}
			for index := range page.Data {
				if urls := previewByJob[jobIDs[index]]; len(urls) > 0 {
					page.Data[index].PreviewURLs = urls
				}
			}
		}
	}
	return page, nil
}

// HideUsageLogs marks accepted Jobs as hidden from the ordinary usage log.
// IDs are decoded and validated here so repository implementations only ever
// receive tenant-scoped storage identities.
func (catalog *Catalog) HideUsageLogs(ctx context.Context, request UsageLogHideRequest) (int, error) {
	repository, ok := catalog.repository.(UsageLogHideRepository)
	if !ok {
		return 0, fmt.Errorf("usage log repository is not configured")
	}
	tenant, err := DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return 0, fmt.Errorf("%w: tenant_id: %w", ErrInvalidArgument, err)
	}
	if len(request.JobIDs) < 1 || len(request.JobIDs) > MaxPageLimit {
		return 0, fmt.Errorf("%w: job_ids must contain between 1 and %d items", ErrInvalidArgument, MaxPageLimit)
	}
	decoded := make([]string, 0, len(request.JobIDs))
	seen := make(map[string]struct{}, len(request.JobIDs))
	for _, encoded := range request.JobIDs {
		id, decodeErr := DecodeID(encoded, IDJob)
		if decodeErr != nil {
			return 0, fmt.Errorf("%w: job_id: %w", ErrInvalidArgument, decodeErr)
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		decoded = append(decoded, id)
	}
	if len(decoded) == 0 {
		return 0, fmt.Errorf("%w: job_ids must contain at least one unique item", ErrInvalidArgument)
	}
	return repository.HideUsageLogs(ctx, tenant, decoded)
}

// DeleteUsageArtifacts queues a bounded set of exact image identities. IDs are
// decoded here so the repository only receives tenant-scoped storage IDs.
func (catalog *Catalog) DeleteUsageArtifacts(ctx context.Context, request UsageArtifactDeleteRequest) (int, error) {
	repository, ok := catalog.repository.(UsageArtifactDeleteRepository)
	if !ok {
		return 0, fmt.Errorf("usage artifact delete repository is not configured")
	}
	tenant, err := DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return 0, fmt.Errorf("%w: tenant_id: %w", ErrInvalidArgument, err)
	}
	if len(request.Artifacts) < 1 || len(request.Artifacts) > MaxPageLimit {
		return 0, fmt.Errorf("%w: artifacts must contain between 1 and %d items", ErrInvalidArgument, MaxPageLimit)
	}
	decoded := make([]UsageArtifactIdentity, 0, len(request.Artifacts))
	seen := make(map[string]struct{}, len(request.Artifacts))
	for _, item := range request.Artifacts {
		jobID, decodeErr := DecodeID(item.JobID, IDJob)
		if decodeErr != nil {
			return 0, fmt.Errorf("%w: job_id: %w", ErrInvalidArgument, decodeErr)
		}
		artifactID, decodeErr := DecodeID(item.ArtifactID, IDArtifact)
		if decodeErr != nil {
			return 0, fmt.Errorf("%w: artifact_id: %w", ErrInvalidArgument, decodeErr)
		}
		key := jobID + ":" + artifactID
		if _, exists := seen[key]; exists {
			return 0, fmt.Errorf("%w: artifacts must be unique", ErrInvalidArgument)
		}
		seen[key] = struct{}{}
		decoded = append(decoded, UsageArtifactIdentity{JobID: jobID, ArtifactID: artifactID})
	}
	return repository.DeleteUsageArtifacts(ctx, tenant, decoded)
}

func normalizePage(request PageRequest, cursorKind IDKind) (int, string, error) {
	limit := request.Limit
	if limit == 0 {
		limit = DefaultPageLimit
	}
	if limit < 1 || limit > MaxPageLimit {
		return 0, "", fmt.Errorf("%w: page limit must be between 1 and %d", ErrInvalidArgument, MaxPageLimit)
	}
	after := ""
	if request.After != "" {
		var err error
		after, err = DecodeID(request.After, cursorKind)
		if err != nil {
			return 0, "", fmt.Errorf("%w: after: %w", ErrInvalidArgument, err)
		}
	}
	return limit, after, nil
}

func normalizeScopedPage(request ScopedPageRequest, cursorKind IDKind) (string, int, string, error) {
	tenant, err := DecodeID(request.TenantID, IDTenant)
	if err != nil {
		return "", 0, "", fmt.Errorf("%w: tenant_id: %w", ErrInvalidArgument, err)
	}
	limit, after, err := normalizePage(PageRequest{After: request.After, Limit: request.Limit}, cursorKind)
	return tenant, limit, after, err
}

func normalizeChildPage(request ChildPageRequest, parentKind, cursorKind IDKind) (string, string, int, string, error) {
	tenant, limit, after, err := normalizeScopedPage(ScopedPageRequest{TenantID: request.TenantID, After: request.After, Limit: request.Limit}, cursorKind)
	if err != nil {
		return "", "", 0, "", err
	}
	parent, err := DecodeID(request.ParentID, parentKind)
	if err != nil {
		return "", "", 0, "", fmt.Errorf("%w: parent ID: %w", ErrInvalidArgument, err)
	}
	return tenant, parent, limit, after, nil
}

func mapPage[R any, V any](rows []R, limit int, transform func(R) (V, string, error)) (Page[V], error) {
	if len(rows) > limit+1 {
		return Page[V]{}, fmt.Errorf("Catalog Repository exceeded the requested read bound")
	}
	truncated := len(rows) > limit
	visible := rows
	if truncated {
		visible = rows[:limit]
	}
	page := Page[V]{Data: make([]V, 0, len(visible))}
	for index, row := range visible {
		value, cursor, err := transform(row)
		if err != nil {
			return Page[V]{}, fmt.Errorf("map Catalog row %d: %w", index, err)
		}
		page.Data = append(page.Data, value)
		if truncated && index == len(visible)-1 {
			page.NextAfter = cursor
		}
	}
	return page, nil
}

func encodeOwnedIDs(id string, kind IDKind, rowTenant, requestedTenant string) (string, string, error) {
	if rowTenant != requestedTenant {
		return "", "", fmt.Errorf("Catalog Repository returned a record outside the requested Tenant")
	}
	encodedID, err := EncodeID(id, kind)
	if err != nil {
		return "", "", err
	}
	tenantID, err := EncodeID(rowTenant, IDTenant)
	if err != nil {
		return "", "", err
	}
	return encodedID, tenantID, nil
}

func encodeOptionalID(raw *string, kind IDKind) (*string, error) {
	if raw == nil {
		return nil, nil
	}
	encoded, err := EncodeID(*raw, kind)
	return encodedString(encoded), err
}

func encodeOptionalOwnedID(raw *string, kind IDKind) *string {
	if raw == nil {
		return nil
	}
	encoded, err := EncodeID(*raw, kind)
	if err != nil {
		return nil
	}
	return &encoded
}

func encodedString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

var _ CatalogReader = (*Catalog)(nil)
