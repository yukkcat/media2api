package artifact

import "testing"

func TestArtifactContentLifecycle(t *testing.T) {
	t.Parallel()

	path := []ContentStatus{
		ContentReserved,
		ContentTransferring,
		ContentVerifying,
		ContentAvailable,
		ContentQuarantined,
		ContentAvailable,
	}
	for index := 0; index < len(path)-1; index++ {
		if !path[index].CanTransitionTo(path[index+1]) {
			t.Errorf("expected %s -> %s", path[index], path[index+1])
		}
	}
	if !ContentFailed.CanTransitionTo(ContentTransferring) {
		t.Fatal("failed content transfer should be retryable without regenerating media")
	}
	if !ContentAvailable.IsUsable() || ContentQuarantined.IsUsable() {
		t.Fatal("only available content should be usable")
	}
}

func TestArtifactRetentionPreservesDeleteIntent(t *testing.T) {
	t.Parallel()

	path := []RetentionStatus{
		RetentionRetained,
		RetentionDeletePending,
		RetentionDeleting,
		RetentionDeleteFailed,
		RetentionDeleting,
		RetentionDeleted,
	}
	for index := 0; index < len(path)-1; index++ {
		if !path[index].CanTransitionTo(path[index+1]) {
			t.Errorf("expected %s -> %s", path[index], path[index+1])
		}
	}
	if !RetentionDeleted.IsTerminal() {
		t.Fatal("deleted retention should be terminal")
	}
	if RetentionDeleteFailed.CanTransitionTo(RetentionRetained) {
		t.Fatal("delete failure must not lose deletion intent")
	}
}

func TestContentCannotRestartAfterDeleteBegins(t *testing.T) {
	t.Parallel()

	state := State{Content: ContentFailed, Retention: RetentionDeleteFailed}
	if state.CanTransitionContentTo(ContentTransferring) {
		t.Fatal("content transfer cannot restart after deletion begins")
	}
	if !state.CanTransitionRetentionTo(RetentionDeleting) {
		t.Fatal("failed deletion should be retryable")
	}
}
