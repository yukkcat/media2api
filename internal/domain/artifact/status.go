package artifact

import "fmt"

type ContentStatus string

const (
	ContentReserved     ContentStatus = "RESERVED"
	ContentTransferring ContentStatus = "TRANSFERRING"
	ContentVerifying    ContentStatus = "VERIFYING"
	ContentAvailable    ContentStatus = "AVAILABLE"
	ContentQuarantined  ContentStatus = "QUARANTINED"
	ContentFailed       ContentStatus = "FAILED"
)

var contentTransitions = map[ContentStatus]map[ContentStatus]struct{}{
	ContentReserved: {
		ContentTransferring: {},
		ContentFailed:       {},
	},
	ContentTransferring: {
		ContentVerifying: {},
		ContentFailed:    {},
	},
	ContentVerifying: {
		ContentAvailable:   {},
		ContentQuarantined: {},
		ContentFailed:      {},
	},
	ContentAvailable: {
		ContentQuarantined: {},
	},
	ContentQuarantined: {
		ContentAvailable: {},
	},
	ContentFailed: {
		ContentTransferring: {},
	},
}

func (s ContentStatus) Valid() bool {
	switch s {
	case ContentReserved, ContentTransferring, ContentVerifying,
		ContentAvailable, ContentQuarantined, ContentFailed:
		return true
	default:
		return false
	}
}

func (s ContentStatus) CanTransitionTo(next ContentStatus) bool {
	_, ok := contentTransitions[s][next]
	return ok
}

func (s ContentStatus) ValidateTransition(next ContentStatus) error {
	if !s.Valid() || !next.Valid() || !s.CanTransitionTo(next) {
		return fmt.Errorf("artifact content cannot transition from %s to %s", s, next)
	}
	return nil
}

func (s ContentStatus) IsUsable() bool {
	return s == ContentAvailable
}

type RetentionStatus string

const (
	RetentionRetained      RetentionStatus = "RETAINED"
	RetentionDeletePending RetentionStatus = "DELETE_PENDING"
	RetentionDeleting      RetentionStatus = "DELETING"
	RetentionDeleteFailed  RetentionStatus = "DELETE_FAILED"
	RetentionDeleted       RetentionStatus = "DELETED"
)

var retentionTransitions = map[RetentionStatus]map[RetentionStatus]struct{}{
	RetentionRetained: {
		RetentionDeletePending: {},
	},
	RetentionDeletePending: {
		RetentionDeleting: {},
	},
	RetentionDeleting: {
		RetentionDeleted:      {},
		RetentionDeleteFailed: {},
	},
	RetentionDeleteFailed: {
		RetentionDeleting: {},
	},
}

func (s RetentionStatus) Valid() bool {
	switch s {
	case RetentionRetained, RetentionDeletePending, RetentionDeleting,
		RetentionDeleteFailed, RetentionDeleted:
		return true
	default:
		return false
	}
}

func (s RetentionStatus) CanTransitionTo(next RetentionStatus) bool {
	_, ok := retentionTransitions[s][next]
	return ok
}

func (s RetentionStatus) ValidateTransition(next RetentionStatus) error {
	if !s.Valid() || !next.Valid() || !s.CanTransitionTo(next) {
		return fmt.Errorf("artifact retention cannot transition from %s to %s", s, next)
	}
	return nil
}

func (s RetentionStatus) IsTerminal() bool {
	return s == RetentionDeleted
}

type State struct {
	Content   ContentStatus
	Retention RetentionStatus
}

func (s State) Validate() error {
	if !s.Content.Valid() {
		return fmt.Errorf("invalid artifact content status %q", s.Content)
	}
	if !s.Retention.Valid() {
		return fmt.Errorf("invalid artifact retention status %q", s.Retention)
	}
	return nil
}

func (s State) CanTransitionContentTo(next ContentStatus) bool {
	return s.Retention == RetentionRetained && s.Content.CanTransitionTo(next)
}

func (s State) CanTransitionRetentionTo(next RetentionStatus) bool {
	return s.Retention.CanTransitionTo(next)
}
