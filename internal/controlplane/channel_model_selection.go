package controlplane

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/yukkcat/media2api/internal/idgen"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
)

// Selection changes are a delta, never a replacement of an incomplete catalog.
// Removal excludes the named channel from a new revision; accepted Jobs keep theirs.
type ChannelModelSelection struct {
	TenantID, ChannelID string
	ExpectedVersion     int64
	Add                 []string
	Mappings            []ChannelModelMapping
	RemoveRevisionIDs   []string
	TemplateRevision    string
	Actor               string
	defaults            ModelRevisionCreate
	ids                 idgen.Generator
	plugins             *PluginCatalog
}

// ExpectedRevisionID is required to change an existing channel mapping. PublicID
// identifies a shared model; mapping edits never rename that shared resource.
type ChannelModelMapping struct {
	PublicID           string `json:"public_id"`
	UpstreamModelID    string `json:"upstream_model_id"`
	ExpectedRevisionID string `json:"expected_revision_id,omitempty"`
	Priority           *int   `json:"priority,omitempty"`
	Weight             *int   `json:"weight,omitempty"`
}

type ChannelModelSelectionStore interface {
	SaveChannelModelSelection(context.Context, ChannelModelSelection) (ChannelRecord, error)
}

type ChannelModelSelectionManager struct {
	store   ChannelModelSelectionStore
	ids     idgen.Generator
	plugins *PluginCatalog
	domain  string
}

func NewChannelModelSelectionManager(store ChannelModelSelectionStore, ids idgen.Generator, plugins *PluginCatalog, domain string) (*ChannelModelSelectionManager, error) {
	if store == nil || ids == nil || plugins == nil || strings.TrimSpace(domain) == "" {
		return nil, fmt.Errorf("channel model selection dependencies are required")
	}
	return &ChannelModelSelectionManager{store: store, ids: ids, plugins: plugins, domain: domain}, nil
}

func (request ChannelModelSelection) NewIdentity(kind IDKind) (string, error) {
	value, err := request.ids.New(string(kind))
	if err != nil {
		return "", err
	}
	return DecodeID(value, kind)
}

func (request ChannelModelSelection) RevisionDefaults() ModelRevisionCreate { return request.defaults }
func (request ChannelModelSelection) ResolveAdapter(protocol, adapter string) (string, error) {
	if protocol == "CUSTOM" && adapter == "custom-json/v1" && request.TemplateRevision != "" {
		return adapter, nil // Exact package validation is transactional in the store.
	}
	if adapter == "" {
		// Older channels predate an explicit binding. Resolve only an unambiguous
		// installed provider; protocol names cannot select arbitrary code.
		for _, descriptor := range request.plugins.descriptors {
			binding := descriptor.ProviderBinding
			if binding == nil || binding.Protocol != protocol || descriptor.Manifest.Lifecycle != "published" {
				continue
			}
			if adapter != "" {
				return "", fmt.Errorf("%w: please select a channel plugin first", ErrInvalidArgument)
			}
			adapter = binding.AdapterRevision
		}
	}
	return adapter, request.plugins.validateChannelBinding(protocol, adapter)
}

func (manager *ChannelModelSelectionManager) SaveChannelModelSelection(ctx context.Context, request ChannelModelSelection) (ChannelRecord, error) {
	if manager == nil {
		return ChannelRecord{}, ErrChannelModelsUnavailable
	}
	var err error
	request.TenantID, request.ChannelID, err = normalizeProviderStatusIDs(request.TenantID, request.ChannelID)
	if err != nil {
		return ChannelRecord{}, err
	}
	changes := len(request.Add) + len(request.Mappings) + len(request.RemoveRevisionIDs)
	if request.ExpectedVersion < 1 || changes == 0 || changes > 500 {
		return ChannelRecord{}, fmt.Errorf("%w: provide a current channel version and 1 to 500 selection changes", ErrInvalidArgument)
	}
	seen := map[string]bool{}
	request.Add = append([]string{}, request.Add...)
	for i, name := range request.Add {
		name = strings.TrimSpace(name)
		// Real upstream IDs (including project paths) must not need invented aliases.
		if !validPluginCatalogText(name, 256) || seen[name] {
			return ChannelRecord{}, fmt.Errorf("%w: model IDs must be unique, non-empty and at most 256 bytes", ErrInvalidArgument)
		}
		seen[name] = true
		request.Add[i] = name
	}
	sort.Strings(request.Add)
	request.Mappings = append([]ChannelModelMapping{}, request.Mappings...)
	for i, mapping := range request.Mappings {
		mapping.PublicID = strings.TrimSpace(mapping.PublicID)
		mapping.UpstreamModelID = strings.TrimSpace(mapping.UpstreamModelID)
		if !validPluginCatalogText(mapping.PublicID, 256) || !validPluginCatalogText(mapping.UpstreamModelID, 256) || seen[mapping.PublicID] {
			return ChannelRecord{}, fmt.Errorf("%w: mappings require unique public names and non-empty upstream IDs of at most 256 bytes", ErrInvalidArgument)
		}
		seen[mapping.PublicID] = true
		if mapping.ExpectedRevisionID != "" {
			mapping.ExpectedRevisionID, err = DecodeID(mapping.ExpectedRevisionID, IDModelRevision)
			if err != nil {
				return ChannelRecord{}, fmt.Errorf("%w: invalid expected model revision: %w", ErrInvalidArgument, err)
			}
		}
		for name, value := range map[string]*int{
			"priority": mapping.Priority,
			"weight":   mapping.Weight,
		} {
			if value == nil {
				continue
			}
			minimum := 1
			if name != "weight" {
				minimum = 0
			}
			if *value < minimum || *value > 1_000_000 {
				return ChannelRecord{}, fmt.Errorf("%w: %s must be between %d and 1000000", ErrInvalidArgument, name, minimum)
			}
		}
		request.Mappings[i] = mapping
	}
	sort.Slice(request.Mappings, func(i, j int) bool { return request.Mappings[i].PublicID < request.Mappings[j].PublicID })
	request.RemoveRevisionIDs = append([]string{}, request.RemoveRevisionIDs...)
	seen = map[string]bool{}
	for i, id := range request.RemoveRevisionIDs {
		raw, err := DecodeID(id, IDModelRevision)
		if err != nil || seen[raw] {
			return ChannelRecord{}, fmt.Errorf("%w: removal must name unique model revision IDs", ErrInvalidArgument)
		}
		seen[raw] = true
		request.RemoveRevisionIDs[i] = raw
	}
	sort.Strings(request.RemoveRevisionIDs)
	if err := validateTemplateActor(request.Actor); err != nil {
		return ChannelRecord{}, fmt.Errorf("%w: %w", ErrInvalidArgument, err)
	}
	request.TemplateRevision = strings.TrimSpace(request.TemplateRevision)
	if request.TemplateRevision != "" && !validPluginCatalogText(request.TemplateRevision, 128) {
		return ChannelRecord{}, fmt.Errorf("%w: invalid template revision", ErrInvalidArgument)
	}
	defaults := manager.selectionDefaults(request.TenantID)
	request.ids, request.plugins, request.defaults = defaults.ids, defaults.plugins, defaults.defaults
	return manager.store.SaveChannelModelSelection(ctx, request)
}

func (manager *ChannelModelSelectionManager) selectionDefaults(tenantID string) ChannelModelSelection {
	request := ChannelModelSelection{TenantID: tenantID, ids: manager.ids, plugins: manager.plugins}
	// These are platform defaults, not guessed supplier capability declarations.
	// No model-specific capability allowlist is inferred from a /models response.
	// An empty provider-option allowlist defers option support to the selected
	// Provider Route; transport/resource limits still apply independently.
	request.defaults = ModelRevisionCreate{Status: "PUBLISHED", SchedulingDomainID: manager.domain,
		Capabilities:        intake.Capabilities{MediaKind: media.KindImage, Operations: []media.Operation{media.OperationGenerate, media.OperationEdit, media.OperationVariation, media.OperationUpscale}, MaxOutputs: math.MaxInt32, MaxInputs: math.MaxInt32, SupportsMask: true},
		PartialOutputPolicy: "REQUIRE_ALL"}
	return request
}
