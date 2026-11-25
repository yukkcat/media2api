package providerhealth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/retrypolicy"
)

const (
	SchemaVersion          = 1
	MaximumSnapshotTargets = 1024
)

var (
	ErrDeliveryLeaseLost  = errors.New("Provider Health Observation delivery lease was lost")
	ErrProjectionNotReady = errors.New("Provider Health Projection is not ready")
	ErrProjectionCorrupt  = errors.New("Provider Health Projection is corrupt")
	ErrSnapshotStale      = errors.New("Provider Health Snapshot does not cover current routing candidates")
)

type Scope string

const (
	ScopeChannel    Scope = "CHANNEL"
	ScopeCredential Scope = "CREDENTIAL"
	ScopeRoute      Scope = "ROUTE"
)

func (scope Scope) Valid() bool {
	return scope == ScopeChannel || scope == ScopeCredential || scope == ScopeRoute
}

type Signal string

const (
	SignalRecovered      Signal = "RECOVERED"
	SignalRateLimited    Signal = "RATE_LIMITED"
	SignalAuthentication Signal = "AUTHENTICATION"
	SignalTransport      Signal = "TRANSPORT"
	SignalProvider       Signal = "PROVIDER"
	SignalInternal       Signal = "INTERNAL"
)

func (signal Signal) Valid() bool {
	switch signal {
	case SignalRecovered, SignalRateLimited, SignalAuthentication,
		SignalTransport, SignalProvider, SignalInternal:
		return true
	default:
		return false
	}
}

// Record is the immutable Submit fact before PostgreSQL assigns its ordering
// sequence. One recovered Route record clears both of its projected targets.
type Record struct {
	SourceAttemptEventID string
	TenantID             string
	JobID                string
	AttemptID            string
	ChannelID            string
	CredentialID         string
	Scope                Scope
	Signal               Signal
	UpstreamStatus       int
	RetryAfter           time.Duration
	CooldownDisabled     bool
	Cooldown             time.Duration
	OccurredAt           time.Time
}

func (record Record) Validate() error {
	for name, value := range map[string]string{
		"source Attempt event ID": record.SourceAttemptEventID,
		"Tenant ID":               record.TenantID,
		"Job ID":                  record.JobID,
		"Attempt ID":              record.AttemptID,
		"Channel ID":              record.ChannelID,
		"Credential ID":           record.CredentialID,
	} {
		if !canonicalULID(value) {
			return fmt.Errorf("%s must be a canonical ULID", name)
		}
	}
	if !record.Scope.Valid() || !record.Signal.Valid() {
		return fmt.Errorf("Provider Health Observation scope or signal is invalid")
	}
	if record.UpstreamStatus != 0 && (record.UpstreamStatus < 100 || record.UpstreamStatus > 599) {
		return fmt.Errorf("Provider Health Observation upstream status is invalid")
	}
	if record.RetryAfter < 0 || record.Cooldown < 0 || record.Cooldown > 24*time.Hour || record.OccurredAt.IsZero() {
		return fmt.Errorf("Provider Health Observation timing is invalid")
	}
	switch record.Signal {
	case SignalRecovered:
		if record.Scope != ScopeRoute || record.RetryAfter != 0 {
			return fmt.Errorf("recovered Provider Health Observation must target the Route without Retry-After")
		}
	case SignalRateLimited, SignalAuthentication:
		if record.Scope != ScopeCredential {
			return fmt.Errorf("Credential failure signal must target a Credential")
		}
	case SignalTransport, SignalProvider, SignalInternal:
		if record.Scope != ScopeChannel {
			return fmt.Errorf("Channel failure signal must target a Channel")
		}
	}
	return nil
}

type Observation struct {
	Sequence int64
	Record
	AttemptCount int
}

func (observation Observation) Validate() error {
	if observation.Sequence < 1 || observation.AttemptCount < 0 {
		return fmt.Errorf("Provider Health Observation sequence or delivery attempt is invalid")
	}
	return observation.Record.Validate()
}

func RecordFromSubmission(
	sourceAttemptEventID string,
	tenantID string,
	jobID string,
	attemptID string,
	channelID string,
	credentialID string,
	cooldownEnabled bool,
	cooldownStatusCodes string,
	cooldownSeconds int,
	submission provider.Submission,
	occurredAt time.Time,
) (Record, bool, error) {
	if err := submission.Validate(); err != nil {
		return Record{}, false, fmt.Errorf("provider submission: %w", err)
	}
	record := Record{
		SourceAttemptEventID: sourceAttemptEventID,
		TenantID:             tenantID,
		JobID:                jobID,
		AttemptID:            attemptID,
		ChannelID:            channelID,
		CredentialID:         credentialID,
		OccurredAt:           occurredAt.UTC(),
	}
	switch submission.Disposition {
	case provider.SubmissionAccepted, provider.SubmissionCompleted:
		record.Scope = ScopeRoute
		record.Signal = SignalRecovered
	default:
		if submission.Failure == nil {
			return Record{}, false, fmt.Errorf("provider submission has no failure evidence")
		}
		record.RetryAfter = submission.Failure.RetryAfter
		record.UpstreamStatus = submission.Failure.UpstreamStatus
		customCooldownCodes := strings.TrimSpace(cooldownStatusCodes) != ""
		record.CooldownDisabled = !cooldownEnabled
		if customCooldownCodes && !retrypolicy.MatchesStatusCodes(cooldownStatusCodes, record.UpstreamStatus) {
			record.CooldownDisabled = true
		}
		if cooldownSeconds > 0 {
			record.Cooldown = time.Duration(cooldownSeconds) * time.Second
		}
		switch submission.Failure.Class {
		case provider.FailureRateLimited:
			record.Scope, record.Signal = ScopeCredential, SignalRateLimited
		case provider.FailureAuthentication:
			record.Scope, record.Signal = ScopeCredential, SignalAuthentication
		case provider.FailureTransport:
			record.Scope, record.Signal = ScopeChannel, SignalTransport
		case provider.FailureProvider:
			record.Scope, record.Signal = ScopeChannel, SignalProvider
		case provider.FailureInternal:
			record.Scope, record.Signal = ScopeChannel, SignalInternal
		case provider.FailureInvalidRequest:
			if !customCooldownCodes {
				return Record{}, false, nil
			}
			record.Scope, record.Signal = ScopeChannel, SignalProvider
		case provider.FailureCanceled:
			return Record{}, false, nil
		default:
			return Record{}, false, fmt.Errorf("unsupported provider failure class %q", submission.Failure.Class)
		}
	}
	if err := record.Validate(); err != nil {
		return Record{}, false, err
	}
	return record, true, nil
}

func RecoveredRecord(
	sourceAttemptEventID string,
	tenantID string,
	jobID string,
	attemptID string,
	channelID string,
	credentialID string,
	occurredAt time.Time,
) (Record, error) {
	record := Record{
		SourceAttemptEventID: sourceAttemptEventID,
		TenantID:             tenantID,
		JobID:                jobID,
		AttemptID:            attemptID,
		ChannelID:            channelID,
		CredentialID:         credentialID,
		Scope:                ScopeRoute,
		Signal:               SignalRecovered,
		OccurredAt:           occurredAt.UTC(),
	}
	return record, record.Validate()
}

type Target struct {
	Scope        Scope
	TenantID     string
	ChannelID    string
	CredentialID string
}

func ChannelTarget(tenantID, channelID string) Target {
	return Target{Scope: ScopeChannel, TenantID: tenantID, ChannelID: channelID}
}

func CredentialTarget(tenantID, channelID, credentialID string) Target {
	return Target{Scope: ScopeCredential, TenantID: tenantID, ChannelID: channelID, CredentialID: credentialID}
}

func (target Target) Validate() error {
	if target.Scope != ScopeChannel && target.Scope != ScopeCredential {
		return fmt.Errorf("Provider Health target scope %q is invalid", target.Scope)
	}
	if !canonicalULID(target.TenantID) || !canonicalULID(target.ChannelID) {
		return fmt.Errorf("Provider Health target Tenant and Channel IDs must be canonical ULIDs")
	}
	if target.Scope == ScopeChannel && target.CredentialID != "" {
		return fmt.Errorf("Channel health target cannot contain a Credential ID")
	}
	if target.Scope == ScopeCredential && !canonicalULID(target.CredentialID) {
		return fmt.Errorf("Credential health target requires a canonical Credential ID")
	}
	return nil
}

func (record Record) Targets() []Target {
	channel := ChannelTarget(record.TenantID, record.ChannelID)
	credential := CredentialTarget(record.TenantID, record.ChannelID, record.CredentialID)
	switch record.Scope {
	case ScopeChannel:
		return []Target{channel}
	case ScopeCredential:
		return []Target{credential}
	case ScopeRoute:
		return []Target{channel, credential}
	default:
		return nil
	}
}

type State struct {
	Target              Target
	LastSequence        int64
	ConsecutiveFailures int
	CooldownUntil       time.Time
	Signal              Signal
	UpdatedAt           time.Time
}

func (state State) Exists() bool { return state.LastSequence > 0 }

func (state State) CoolingAt(now time.Time) bool {
	return state.Exists() && !state.CooldownUntil.IsZero() && now.Before(state.CooldownUntil)
}

func (state State) Validate() error {
	if err := state.Target.Validate(); err != nil {
		return err
	}
	if state.LastSequence < 1 || !state.Signal.Valid() || state.UpdatedAt.IsZero() {
		return fmt.Errorf("Provider Health state identity is invalid")
	}
	if state.Signal == SignalRecovered {
		if state.ConsecutiveFailures != 0 || !state.CooldownUntil.IsZero() {
			return fmt.Errorf("recovered Provider Health state cannot retain failures or Cooldown")
		}
		return nil
	}
	if state.ConsecutiveFailures < 1 || !state.CooldownUntil.IsZero() && !state.CooldownUntil.After(state.UpdatedAt) {
		return fmt.Errorf("failed Provider Health state requires failures and a future Cooldown")
	}
	return nil
}

// Snapshot is an immutable, bounded set of health reads captured before a
// PostgreSQL Job lock is taken. A covered target without State is healthy.
type Snapshot struct {
	capturedAt time.Time
	generation string
	covered    map[Target]State
}

func NewSnapshot(capturedAt time.Time, generation string, targets []Target, states []State) (Snapshot, error) {
	if capturedAt.IsZero() || strings.TrimSpace(generation) == "" || generation != strings.TrimSpace(generation) {
		return Snapshot{}, fmt.Errorf("Provider Health Snapshot time and generation are required")
	}
	if len(targets) > MaximumSnapshotTargets {
		return Snapshot{}, fmt.Errorf("Provider Health Snapshot exceeds %d targets", MaximumSnapshotTargets)
	}
	covered := make(map[Target]State, len(targets))
	for index, target := range targets {
		if err := target.Validate(); err != nil {
			return Snapshot{}, fmt.Errorf("Provider Health Snapshot target %d: %w", index, err)
		}
		if _, duplicate := covered[target]; duplicate {
			return Snapshot{}, fmt.Errorf("Provider Health Snapshot contains duplicate target")
		}
		covered[target] = State{Target: target}
	}
	for index, state := range states {
		if err := state.Validate(); err != nil {
			return Snapshot{}, fmt.Errorf("Provider Health Snapshot state %d: %w", index, err)
		}
		if _, found := covered[state.Target]; !found {
			return Snapshot{}, fmt.Errorf("Provider Health Snapshot state was not requested")
		}
		if covered[state.Target].Exists() {
			return Snapshot{}, fmt.Errorf("Provider Health Snapshot contains duplicate state")
		}
		covered[state.Target] = state
	}
	snapshot := Snapshot{capturedAt: capturedAt.UTC(), generation: generation, covered: covered}
	return snapshot, snapshot.Validate()
}

func (snapshot Snapshot) CapturedAt() time.Time { return snapshot.capturedAt }
func (snapshot Snapshot) Generation() string    { return snapshot.generation }

func (snapshot Snapshot) Validate() error {
	if snapshot.capturedAt.IsZero() || strings.TrimSpace(snapshot.generation) == "" ||
		snapshot.generation != strings.TrimSpace(snapshot.generation) {
		return fmt.Errorf("Provider Health Snapshot time and generation are required")
	}
	if len(snapshot.covered) > MaximumSnapshotTargets {
		return fmt.Errorf("Provider Health Snapshot exceeds %d targets", MaximumSnapshotTargets)
	}
	for target, state := range snapshot.covered {
		if err := target.Validate(); err != nil {
			return err
		}
		if state.Target != target {
			return fmt.Errorf("Provider Health Snapshot state target does not match its key")
		}
		if state.Exists() {
			if err := state.Validate(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (snapshot Snapshot) Lookup(target Target) (State, error) {
	state, found := snapshot.covered[target]
	if !found {
		return State{}, ErrSnapshotStale
	}
	return state, nil
}

type Reader interface {
	Read(context.Context, []Target) (Snapshot, error)
}

type Policy struct {
	BaseCooldown      time.Duration
	MaximumCooldown   time.Duration
	MaximumRetryAfter time.Duration
	FailureWindow     time.Duration
	StateTTL          time.Duration
	RebuildLookback   time.Duration
}

func DefaultPolicy() Policy {
	return Policy{
		BaseCooldown:      2 * time.Second,
		MaximumCooldown:   5 * time.Minute,
		MaximumRetryAfter: 15 * time.Minute,
		FailureWindow:     10 * time.Minute,
		StateTTL:          25 * time.Hour,
		RebuildLookback:   25 * time.Hour,
	}
}

func (policy Policy) Validate() error {
	if policy.BaseCooldown <= 0 || policy.MaximumCooldown < policy.BaseCooldown ||
		policy.MaximumRetryAfter < policy.BaseCooldown || policy.FailureWindow <= 0 ||
		policy.StateTTL < policy.MaximumCooldown || policy.RebuildLookback < policy.FailureWindow {
		return fmt.Errorf("Provider Health policy durations are inconsistent")
	}
	return nil
}

func canonicalULID(value string) bool {
	parsed, err := ulid.ParseStrict(value)
	return err == nil && parsed.String() == value
}
