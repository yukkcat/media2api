package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	customin "github.com/yukkcat/media2api/internal/protocol/inbound/custom"
)

type clientProtocolTemplateQueriesStub struct {
	rows  []postgresdb.ListClientProtocolTemplateRevisionsRow
	err   error
	limit int32
}

func (stub *clientProtocolTemplateQueriesStub) ListClientProtocolTemplateRevisions(_ context.Context, params postgresdb.ListClientProtocolTemplateRevisionsParams) ([]postgresdb.ListClientProtocolTemplateRevisionsRow, error) {
	stub.limit = params.ReadLimit
	if stub.err != nil {
		return nil, stub.err
	}
	return append([]postgresdb.ListClientProtocolTemplateRevisionsRow(nil), stub.rows...), nil
}

func TestClientProtocolTemplateRepositorySeparatesCreateAndReadCatalogs(t *testing.T) {
	t.Parallel()

	published := testClientRepositoryTemplate(t, "openai-async-v1")
	retired := testClientRepositoryTemplate(t, "legacy-v1")
	publishedDefinition, err := published.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	publishedChecksum, err := published.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	retiredDefinition, err := retired.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	retiredChecksum, err := retired.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	stub := &clientProtocolTemplateQueriesStub{rows: []postgresdb.ListClientProtocolTemplateRevisionsRow{
		{Revision: published.Revision(), Protocol: customin.Protocol, AdapterRevision: customin.AdapterRevision, Definition: publishedDefinition, ChecksumSha256: publishedChecksum[:], Status: "PUBLISHED"},
		{Revision: retired.Revision(), Protocol: customin.Protocol, AdapterRevision: customin.AdapterRevision, Definition: retiredDefinition, ChecksumSha256: retiredChecksum[:], Status: "RETIRED"},
	}}
	catalog, err := newClientProtocolTemplateRepository(stub).LoadCatalog(context.Background())
	if err != nil {
		t.Fatalf("LoadCatalog() error = %v", err)
	}
	if stub.limit != clientProtocolTemplateReadLimit {
		t.Fatalf("read limit = %d, want %d", stub.limit, clientProtocolTemplateReadLimit)
	}
	if _, found := catalog.ResolveForCreate(published.Revision()); !found {
		t.Fatal("published Client Template was not available for create")
	}
	if _, found := catalog.ResolveForCreate(retired.Revision()); found {
		t.Fatal("retired Client Template was available for create")
	}
	if resolved, createAllowed, found := catalog.ResolveForIntake(retired.Revision()); !found || createAllowed || resolved == nil || resolved.Revision() != retired.Revision() {
		t.Fatalf("retired Client Template intake resolution = template:%v create:%t found:%t", resolved, createAllowed, found)
	}
	if _, found := catalog.Resolve(retired.Revision()); !found {
		t.Fatal("retired Client Template was not available for existing Job reads")
	}
}

func TestClientProtocolTemplateRepositoryRejectsInvalidRows(t *testing.T) {
	t.Parallel()

	compiled := testClientRepositoryTemplate(t, "images-v1")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	base := postgresdb.ListClientProtocolTemplateRevisionsRow{
		Revision: compiled.Revision(), Protocol: customin.Protocol, AdapterRevision: customin.AdapterRevision,
		Definition: definition, ChecksumSha256: checksum[:], Status: "PUBLISHED",
	}
	tests := []struct {
		name   string
		mutate func(*postgresdb.ListClientProtocolTemplateRevisionsRow)
	}{
		{name: "checksum", mutate: func(row *postgresdb.ListClientProtocolTemplateRevisionsRow) {
			row.ChecksumSha256 = make([]byte, sha256.Size)
		}},
		{name: "protocol", mutate: func(row *postgresdb.ListClientProtocolTemplateRevisionsRow) { row.Protocol = "OPENAI" }},
		{name: "adapter", mutate: func(row *postgresdb.ListClientProtocolTemplateRevisionsRow) {
			row.AdapterRevision = "custom-client-json/v2"
		}},
		{name: "status", mutate: func(row *postgresdb.ListClientProtocolTemplateRevisionsRow) { row.Status = "DRAFT" }},
		{name: "revision", mutate: func(row *postgresdb.ListClientProtocolTemplateRevisionsRow) { row.Revision = "other-v1" }},
		{name: "definition", mutate: func(row *postgresdb.ListClientProtocolTemplateRevisionsRow) {
			row.Definition = []byte(`{"revision":"other-v1"}`)
		}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			row := base
			test.mutate(&row)
			if _, err := newClientProtocolTemplateRepository(&clientProtocolTemplateQueriesStub{rows: []postgresdb.ListClientProtocolTemplateRevisionsRow{row}}).LoadCatalog(context.Background()); err == nil {
				t.Fatal("LoadCatalog() accepted invalid row")
			}
		})
	}
}

func TestClientProtocolTemplateRepositoryRejectsTruncationAndQueryErrors(t *testing.T) {
	t.Parallel()

	tooMany := make([]postgresdb.ListClientProtocolTemplateRevisionsRow, MaxClientProtocolTemplateRevisions+1)
	for index := range tooMany {
		tooMany[index].Revision = "template-" + string(rune('a'+index%26))
	}
	if _, err := newClientProtocolTemplateRepository(&clientProtocolTemplateQueriesStub{rows: tooMany}).LoadCatalog(context.Background()); err == nil {
		t.Fatal("LoadCatalog() accepted a truncated Client Template page")
	}
	queryErr := errors.New("database unavailable")
	if _, err := newClientProtocolTemplateRepository(&clientProtocolTemplateQueriesStub{err: queryErr}).LoadCatalog(context.Background()); !errors.Is(err, queryErr) {
		t.Fatalf("LoadCatalog() error = %v, want %v", err, queryErr)
	}
}

func TestClientProtocolTemplateRepositoryRejectsNilContext(t *testing.T) {
	t.Parallel()
	var nilContext context.Context
	if _, err := newClientProtocolTemplateRepository(&clientProtocolTemplateQueriesStub{}).LoadCatalog(nilContext); err == nil {
		t.Fatal("LoadCatalog() accepted nil context")
	}
}

func testClientRepositoryTemplate(t *testing.T, revision string) *customin.Template {
	t.Helper()
	template, err := customin.Compile(customin.Definition{
		Revision: revision,
		Mode:     customin.ModeAsync,
		Request: customin.RequestMapping{
			Kind: media.KindImage, Operation: media.OperationGenerate,
			ModelPath: "model", PromptPath: "prompt",
		},
		Response: customin.ResponseMapping{
			Projection: customin.ProjectionMetadata,
			Accepted:   json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Pending:    json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Succeeded:  json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Failed:     json.RawMessage(`{"id":{"$ref":"job.id"}}`),
			Canceled:   json.RawMessage(`{"id":{"$ref":"job.id"}}`),
		},
	})
	if err != nil {
		t.Fatalf("compile Client Template: %v", err)
	}
	return template
}
