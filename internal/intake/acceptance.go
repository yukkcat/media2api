package intake

import (
	"fmt"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/media"
)

func (a Acceptance) Validate() error {
	if err := a.Client.Validate(); err != nil {
		return fmt.Errorf("authenticated Client: %w", err)
	}
	if a.Job.ID == "" || a.Job.ModelRevisionID == "" || a.Job.SchedulingDomainID == "" {
		return fmt.Errorf("Job acceptance identity is incomplete")
	}
	if err := a.Job.ClientProtocol.Validate(); err != nil {
		return fmt.Errorf("Job Client Protocol identity: %w", err)
	}
	if a.Job.TenantID != a.Client.TenantID || a.Job.ClientKeyID != a.Client.ClientKeyID {
		return fmt.Errorf("Job ownership does not match authenticated Client")
	}
	if a.Job.Version != 1 {
		return fmt.Errorf("accepted Job version must be one")
	}
	if a.Job.Status != job.StatusQueued && a.Job.Status != job.StatusPreparingInputs {
		return fmt.Errorf("accepted Job has invalid initial status %q", a.Job.Status)
	}
	if err := a.Job.CanonicalRequest.Validate(); err != nil {
		return fmt.Errorf("Canonical Request: %w", err)
	}
	if err := validateInputPreparations(a.Job.CanonicalRequest, a.Job.Status, a.InputPreparations); err != nil {
		return err
	}
	if !a.Job.PartialOutputPolicy.Valid() {
		return fmt.Errorf("Job partial output policy is invalid")
	}
	if a.Job.CreatedAt.IsZero() || !a.Job.CreatedAt.Equal(a.Job.UpdatedAt) {
		return fmt.Errorf("accepted Job timestamps are invalid")
	}
	if a.Event.ID == "" || a.Event.JobID != a.Job.ID || a.Event.JobVersion != a.Job.Version || a.Event.Type != EventJobAccepted || !a.Event.OccurredAt.Equal(a.Job.CreatedAt) {
		return fmt.Errorf("initial Job event does not match accepted Job")
	}
	if a.Outbox.ID == "" || a.Outbox.JobID != a.Job.ID || a.Outbox.JobVersion != a.Job.Version || a.Outbox.SchedulingDomainID != a.Job.SchedulingDomainID || !a.Outbox.AvailableAt.Equal(a.Job.CreatedAt) {
		return fmt.Errorf("initial Outbox record does not match accepted Job")
	}
	wantAction := OutboxExecute
	if a.Job.Status == job.StatusPreparingInputs {
		wantAction = OutboxPrepareInputs
	}
	if a.Outbox.Action != wantAction {
		return fmt.Errorf("Outbox action %q does not match Job status %q", a.Outbox.Action, a.Job.Status)
	}
	return nil
}

func validateInputPreparations(request media.Request, status job.Status, preparations []InputPreparation) error {
	if len(preparations) == 0 {
		return nil
	}
	if status != job.StatusPreparingInputs {
		return fmt.Errorf("Input preparations require PREPARING_INPUTS Job status")
	}
	seen := make(map[string]struct{}, len(preparations))
	for index, preparation := range preparations {
		if err := preparation.Validate(); err != nil {
			return fmt.Errorf("Input preparation %d: %w", index, err)
		}
		if _, exists := seen[preparation.ArtifactID]; exists {
			return fmt.Errorf("Input preparation Artifact ID %q is duplicated", preparation.ArtifactID)
		}
		seen[preparation.ArtifactID] = struct{}{}
		var reference string
		switch preparation.Role {
		case InputPreparationRoleInput:
			if preparation.Position >= len(request.Inputs) {
				return fmt.Errorf("Input preparation %d points outside input artifacts", index)
			}
			reference = request.Inputs[preparation.Position].ArtifactID
		case InputPreparationRoleMask:
			if request.Mask == nil {
				return fmt.Errorf("Input mask preparation has no canonical mask slot")
			}
			reference = request.Mask.ArtifactID
		default:
			return fmt.Errorf("Input preparation role %q is invalid", preparation.Role)
		}
		if reference != preparation.ArtifactID {
			return fmt.Errorf("Input preparation %d does not match its canonical Artifact slot", index)
		}
	}
	return nil
}
