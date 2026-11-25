package scheduling

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

const (
	WorkItemSchemaVersion = 1
	MinimumPriority       = 0
	MaximumPriority       = 3
)

type Action string

const (
	ActionPrepareInputs Action = "PREPARE_INPUTS"
	ActionExecute       Action = "EXECUTE"
)

func (a Action) Valid() bool {
	return a == ActionPrepareInputs || a == ActionExecute
}

// WorkItem is the complete, non-authoritative execution projection allowed in Redis.
type WorkItem struct {
	SchemaVersion int       `json:"schema_version"`
	OutboxID      string    `json:"outbox_id"`
	JobID         string    `json:"job_id"`
	JobVersion    uint64    `json:"job_version"`
	TenantID      string    `json:"tenant_id"`
	Action        Action    `json:"action"`
	Priority      int       `json:"priority"`
	AvailableAt   time.Time `json:"available_at"`
}

func (item WorkItem) Validate() error {
	if item.SchemaVersion != WorkItemSchemaVersion {
		return fmt.Errorf("unsupported Work Item schema version %d", item.SchemaVersion)
	}
	for name, value := range map[string]string{
		"Outbox ID": item.OutboxID,
		"Job ID":    item.JobID,
		"Tenant ID": item.TenantID,
	} {
		if !isCanonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if item.JobVersion < 1 || item.JobVersion > math.MaxInt64 {
		return fmt.Errorf("Job version must be between one and %d", int64(math.MaxInt64))
	}
	if !item.Action.Valid() {
		return fmt.Errorf("unsupported Work Item action %q", item.Action)
	}
	if item.Priority < MinimumPriority || item.Priority > MaximumPriority {
		return fmt.Errorf("priority must be between %d and %d", MinimumPriority, MaximumPriority)
	}
	if item.AvailableAt.IsZero() || item.AvailableAt.UnixMilli() < 1 {
		return fmt.Errorf("available time must be a positive Unix millisecond")
	}
	return nil
}

func isCanonicalULID(value string) bool {
	parsed, err := ulid.ParseStrict(value)
	return err == nil && parsed.String() == value
}

func DecodeWorkItem(payload []byte) (WorkItem, error) {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var item WorkItem
	if err := decoder.Decode(&item); err != nil {
		return WorkItem{}, fmt.Errorf("decode Work Item: %w", err)
	}
	if err := ensureJSONEnd(decoder); err != nil {
		return WorkItem{}, err
	}
	if err := item.Validate(); err != nil {
		return WorkItem{}, fmt.Errorf("validate Work Item: %w", err)
	}
	item.AvailableAt = item.AvailableAt.UTC()
	return item, nil
}

func ensureJSONEnd(decoder *json.Decoder) error {
	var trailing any
	err := decoder.Decode(&trailing)
	if err == nil {
		return fmt.Errorf("decode Work Item: payload contains more than one JSON value")
	}
	if err != io.EOF {
		return fmt.Errorf("decode Work Item trailing data: %w", err)
	}
	return nil
}

type OutboxEnvelope struct {
	OutboxID         string
	TenantID         string
	JobID            string
	JobVersion       uint64
	SchedulingDomain string
	Action           Action
	Payload          []byte
	AttemptCount     int
}

func (envelope OutboxEnvelope) WorkItem() (WorkItem, error) {
	item, err := DecodeWorkItem(envelope.Payload)
	if err != nil {
		return WorkItem{}, err
	}
	if item.OutboxID != envelope.OutboxID ||
		item.TenantID != envelope.TenantID ||
		item.JobID != envelope.JobID ||
		item.JobVersion != envelope.JobVersion ||
		item.Action != envelope.Action {
		return WorkItem{}, fmt.Errorf("Work Item payload does not match its Outbox envelope")
	}
	if _, err := ParseDomain(envelope.SchedulingDomain); err != nil {
		return WorkItem{}, err
	}
	return item, nil
}

var domainTagPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*:[0-9]{3}$`)

type Domain struct {
	value string
	tag   string
}

func ParseDomain(value string) (Domain, error) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "m2a:{") || !strings.HasSuffix(value, "}") {
		return Domain{}, fmt.Errorf("scheduling domain must use m2a:{kind:shard} format")
	}
	tag := strings.TrimSuffix(strings.TrimPrefix(value, "m2a:{"), "}")
	if !domainTagPattern.MatchString(tag) {
		return Domain{}, fmt.Errorf("scheduling domain tag %q is invalid", tag)
	}
	return Domain{value: value, tag: tag}, nil
}

func (domain Domain) String() string {
	return domain.value
}

func (domain Domain) EpochKey() string {
	return domain.value + ":epoch"
}

func (domain Domain) WorkKey(jobID string) string {
	return domain.value + ":work:" + jobID
}

func (domain Domain) DelayedKey() string {
	return domain.value + ":delayed"
}

func (domain Domain) ActiveKey() string {
	return domain.value + ":active"
}

func (domain Domain) FairnessKey() string {
	return domain.value + ":fairness"
}

func (domain Domain) LeaseKey(jobID string) string {
	return domain.value + ":lease:" + jobID
}

func (domain Domain) PermitKey(scope PermitScope, scopeID string) string {
	return domain.value + ":permit:" + string(scope) + ":" + scopeID
}

func (domain Domain) ReadyTenantsKey(priority int) string {
	return domain.value + ":ready:tenants:p" + strconv.Itoa(priority)
}

func (domain Domain) ReadyTenantKey(tenantID string, priority int) string {
	return domain.value + ":ready:" + tenantID + ":p" + strconv.Itoa(priority)
}

func (domain Domain) EnqueueKeys(item WorkItem) []string {
	keys := make([]string, 0, 2+2*(MaximumPriority-MinimumPriority+1))
	keys = append(keys, domain.WorkKey(item.JobID), domain.DelayedKey())
	for priority := MinimumPriority; priority <= MaximumPriority; priority++ {
		keys = append(keys, domain.ReadyTenantsKey(priority))
	}
	for priority := MinimumPriority; priority <= MaximumPriority; priority++ {
		keys = append(keys, domain.ReadyTenantKey(item.TenantID, priority))
	}
	return keys
}
