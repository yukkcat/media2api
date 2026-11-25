package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	postgresdb "github.com/yukkcat/media2api/internal/platform/postgres/postgresdb"
	"github.com/yukkcat/media2api/internal/provider"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	providertemplate "github.com/yukkcat/media2api/internal/provider/template"
)

type protocolTemplateQueriesStub struct {
	rows  []postgresdb.ListProtocolTemplateRevisionsRow
	err   error
	limit int32
}

func (stub *protocolTemplateQueriesStub) ListProtocolTemplateRevisions(_ context.Context, params postgresdb.ListProtocolTemplateRevisionsParams) ([]postgresdb.ListProtocolTemplateRevisionsRow, error) {
	stub.limit = params.ReadLimit
	if stub.err != nil {
		return nil, stub.err
	}
	return append([]postgresdb.ListProtocolTemplateRevisionsRow(nil), stub.rows...), nil
}

func TestProtocolTemplateRepositoryLoadsOneExactCatalog(t *testing.T) {
	t.Parallel()
	compiled := testRepositoryTemplate(t, "custom-images/v1")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	stub := &protocolTemplateQueriesStub{rows: []postgresdb.ListProtocolTemplateRevisionsRow{{
		Revision: compiled.Revision(), Protocol: "CUSTOM", AdapterRevision: providertemplate.AdapterRevision,
		Definition: definition, ChecksumSha256: checksum[:], Status: "RETIRED",
	}}}
	catalog, err := newProtocolTemplateRepository(stub).LoadCatalog(context.Background())
	if err != nil {
		t.Fatalf("LoadCatalog() error = %v", err)
	}
	if stub.limit != protocolTemplateReadLimit {
		t.Fatalf("read limit = %d, want %d", stub.limit, protocolTemplateReadLimit)
	}
	revision, found := catalog.Resolve(testRepositorySnapshot(compiled.Revision()))
	if !found || revision.Template == nil {
		t.Fatalf("custom revision not found: %+v, found=%t", revision, found)
	}
	if revision.Template.Revision() != compiled.Revision() || revision.Implementation != providerbuiltin.ImplementationCustomJSONV1 {
		t.Fatalf("resolved revision = %+v", revision)
	}
}

func TestProtocolTemplateRepositoryRejectsInvalidRows(t *testing.T) {
	t.Parallel()
	compiled := testRepositoryTemplate(t, "custom-images/v1")
	definition, err := compiled.DefinitionJSON()
	if err != nil {
		t.Fatal(err)
	}
	checksum, err := compiled.Checksum()
	if err != nil {
		t.Fatal(err)
	}
	base := postgresdb.ListProtocolTemplateRevisionsRow{
		Revision: compiled.Revision(), Protocol: "CUSTOM", AdapterRevision: providertemplate.AdapterRevision,
		Definition: definition, ChecksumSha256: checksum[:], Status: "PUBLISHED",
	}
	tests := []struct {
		name   string
		mutate func(*postgresdb.ListProtocolTemplateRevisionsRow)
	}{
		{name: "checksum", mutate: func(row *postgresdb.ListProtocolTemplateRevisionsRow) { row.ChecksumSha256 = make([]byte, sha256.Size) }},
		{name: "protocol", mutate: func(row *postgresdb.ListProtocolTemplateRevisionsRow) { row.Protocol = "OPENAI" }},
		{name: "adapter", mutate: func(row *postgresdb.ListProtocolTemplateRevisionsRow) { row.AdapterRevision = "custom-json/v2" }},
		{name: "status", mutate: func(row *postgresdb.ListProtocolTemplateRevisionsRow) { row.Status = "DRAFT" }},
		{name: "revision", mutate: func(row *postgresdb.ListProtocolTemplateRevisionsRow) { row.Revision = "other/v1" }},
		{name: "definition", mutate: func(row *postgresdb.ListProtocolTemplateRevisionsRow) {
			row.Definition = []byte(`{"protocol":"CUSTOM"}`)
		}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			row := base
			test.mutate(&row)
			if _, err := newProtocolTemplateRepository(&protocolTemplateQueriesStub{rows: []postgresdb.ListProtocolTemplateRevisionsRow{row}}).LoadCatalog(context.Background()); err == nil {
				t.Fatal("LoadCatalog() accepted invalid row")
			}
		})
	}
}

func TestProtocolTemplateRepositoryRejectsTruncationAndQueryErrors(t *testing.T) {
	t.Parallel()
	tooMany := make([]postgresdb.ListProtocolTemplateRevisionsRow, MaxProtocolTemplateRevisions+1)
	for index := range tooMany {
		tooMany[index].Revision = "template-" + string(rune('a'+index%26))
	}
	if _, err := newProtocolTemplateRepository(&protocolTemplateQueriesStub{rows: tooMany}).LoadCatalog(context.Background()); err == nil {
		t.Fatal("LoadCatalog() accepted a truncated template page")
	}
	queryErr := errors.New("database unavailable")
	if _, err := newProtocolTemplateRepository(&protocolTemplateQueriesStub{err: queryErr}).LoadCatalog(context.Background()); !errors.Is(err, queryErr) {
		t.Fatalf("LoadCatalog() error = %v, want %v", err, queryErr)
	}
}

func TestProtocolTemplateRepositoryRejectsNilContext(t *testing.T) {
	t.Parallel()
	var nilContext context.Context
	if _, err := newProtocolTemplateRepository(&protocolTemplateQueriesStub{}).LoadCatalog(nilContext); err == nil {
		t.Fatal("LoadCatalog() accepted nil context")
	}
}

func testRepositoryTemplate(t *testing.T, revision string) *providertemplate.Template {
	t.Helper()
	var body providertemplate.Value
	if err := json.Unmarshal([]byte(`{"prompt":{"$ref":"request.prompt"}}`), &body); err != nil {
		t.Fatal(err)
	}
	compiled, err := providertemplate.Compile(providertemplate.Definition{
		Revision: revision, Protocol: "CUSTOM",
		Capability: providertemplate.Capability{
			Kinds: []media.Kind{media.KindImage},
			Operations: map[media.Operation]providertemplate.OperationCapability{
				media.OperationGenerate: {MaximumInputs: 0},
			},
		},
		Submit: providertemplate.Operation{
			Method: "POST", Path: "/generate/{model}", Body: body,
			Response: providertemplate.ResponseMapping{Outputs: &providertemplate.OutputMapping{
				ItemsPath: "data", DataPath: "value", Encoding: "base64",
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return compiled
}

func testRepositorySnapshot(revision string) provider.ExecutionSnapshot {
	return provider.ExecutionSnapshot{Protocol: "CUSTOM", AdapterRevision: providertemplate.AdapterRevision, TemplateRevision: revision}
}
