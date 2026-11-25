package scheduling

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
)

func TestDecodeWorkItemIsStrictAndNormalizesTime(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	payload, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	decoded, err := DecodeWorkItem(payload)
	if err != nil {
		t.Fatalf("DecodeWorkItem() error = %v", err)
	}
	if decoded != item || decoded.AvailableAt.Location() != time.UTC {
		t.Fatalf("decoded Work Item = %+v, want %+v in UTC", decoded, item)
	}

	unknown := strings.TrimSuffix(string(payload), "}") + `,"prompt":"must not enter Redis"}`
	if _, err := DecodeWorkItem([]byte(unknown)); err == nil {
		t.Fatal("DecodeWorkItem() accepted an unknown field")
	}
	if _, err := DecodeWorkItem(append(payload, []byte(` {}`)...)); err == nil {
		t.Fatal("DecodeWorkItem() accepted trailing JSON")
	}
}

func TestWorkItemValidationRejectsInvalidExecutionProjection(t *testing.T) {
	t.Parallel()
	tests := []func(*WorkItem){
		func(item *WorkItem) { item.SchemaVersion++ },
		func(item *WorkItem) { item.OutboxID = "out_" + item.OutboxID },
		func(item *WorkItem) { item.JobID = "" },
		func(item *WorkItem) { item.JobVersion = 0 },
		func(item *WorkItem) { item.TenantID = strings.ToLower(item.TenantID) },
		func(item *WorkItem) { item.Action = "DELETE" },
		func(item *WorkItem) { item.Priority = MaximumPriority + 1 },
		func(item *WorkItem) { item.AvailableAt = time.Time{} },
		func(item *WorkItem) { item.AvailableAt = time.UnixMilli(0) },
	}
	for index, mutate := range tests {
		item := validWorkItem()
		mutate(&item)
		if err := item.Validate(); err == nil {
			t.Errorf("case %d: Validate() accepted %+v", index, item)
		}
	}
}

func TestOutboxEnvelopeRejectsPayloadMismatch(t *testing.T) {
	t.Parallel()
	item := validWorkItem()
	payload, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	envelope := OutboxEnvelope{
		OutboxID:         item.OutboxID,
		TenantID:         item.TenantID,
		JobID:            item.JobID,
		JobVersion:       item.JobVersion,
		SchedulingDomain: "m2a:{img:000}",
		Action:           item.Action,
		Payload:          payload,
		AttemptCount:     1,
	}
	if _, err := envelope.WorkItem(); err != nil {
		t.Fatalf("WorkItem() error = %v", err)
	}
	envelope.JobVersion++
	if _, err := envelope.WorkItem(); err == nil {
		t.Fatal("WorkItem() accepted mismatched envelope columns")
	}
}

func TestParseDomainBuildsOneHashSlotKeyspace(t *testing.T) {
	t.Parallel()
	domain, err := ParseDomain("m2a:{img:000}")
	if err != nil {
		t.Fatalf("ParseDomain() error = %v", err)
	}
	keys := domain.EnqueueKeys(validWorkItem())
	if len(keys) != 10 {
		t.Fatalf("key count = %d, want 10", len(keys))
	}
	for _, key := range keys {
		if !strings.Contains(key, "{img:000}") {
			t.Fatalf("key %q does not share the scheduling hash tag", key)
		}
	}
	for _, invalid := range []string{"img:000", "m2a:{img:0}", "m2a:{IMG:000}", "m2a:{img:000}:extra"} {
		if _, err := ParseDomain(invalid); err == nil {
			t.Errorf("ParseDomain(%q) unexpectedly succeeded", invalid)
		}
	}
}

func validWorkItem() WorkItem {
	return WorkItem{
		SchemaVersion: WorkItemSchemaVersion,
		OutboxID:      ulid.MustNew(ulid.Timestamp(time.UnixMilli(1)), strings.NewReader(strings.Repeat("a", 16))).String(),
		JobID:         ulid.MustNew(ulid.Timestamp(time.UnixMilli(2)), strings.NewReader(strings.Repeat("b", 16))).String(),
		JobVersion:    1,
		TenantID:      ulid.MustNew(ulid.Timestamp(time.UnixMilli(3)), strings.NewReader(strings.Repeat("c", 16))).String(),
		Action:        ActionExecute,
		Priority:      MinimumPriority,
		AvailableAt:   time.Date(2026, 8, 30, 10, 0, 0, 0, time.UTC),
	}
}
