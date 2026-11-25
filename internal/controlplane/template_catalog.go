package controlplane

import (
	"context"
	"encoding/json"
	"regexp"
	"time"
)

// TemplateCatalogReader reads persisted lifecycle state, independently of the
// deployed runtime snapshots. A published record is not a fleet readiness claim.
type TemplateCatalogReader interface {
	ListTemplates(context.Context, TemplateListQuery) (TemplatePage, error)
	GetTemplate(context.Context, string, string) (TemplateRecord, error)
}

type TemplateListQuery struct {
	Kind, After, Status string
	Limit               int
}
type TemplatePage struct {
	Data      []TemplateRecord `json:"data"`
	NextAfter string           `json:"next_after,omitempty"`
}
type TemplateRecord struct {
	Kind            string          `json:"kind"`
	Revision        string          `json:"revision"`
	Protocol        string          `json:"protocol"`
	AdapterRevision string          `json:"adapter_revision"`
	Status          string          `json:"status"`
	DraftVersion    *int64          `json:"draft_version,omitempty"`
	Checksum        string          `json:"checksum_sha256"`
	Definition      json.RawMessage `json:"definition,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	PublishedAt     *time.Time      `json:"published_at,omitempty"`
	RetiredAt       *time.Time      `json:"retired_at,omitempty"`
}

var templateCatalogRevision = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$`)

func ValidTemplateCatalogKind(kind string) bool { return kind == "client" || kind == "provider" }
func ValidTemplateCatalogRevision(revision string) bool {
	return templateCatalogRevision.MatchString(revision)
}
