package intake_test

import (
	"testing"

	"github.com/yukkcat/media2api/internal/intake"
)

func TestTargetChannelIsDurableAcrossIndependentSubmissions(t *testing.T) {
	module, _, client := newFixture(t)
	first := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	second := "01ARZ3NDEKTSV4RRFFQ69G5FAW"
	command := validCommand("idem-channel-target", "a lighthouse")
	ctx := intake.WithTargetChannel(t.Context(), first)
	created, err := module.CreateJob(ctx, client, command)
	if err != nil {
		t.Fatal(err)
	}
	if created.Job.CanonicalRequest.TargetChannelID != first {
		t.Fatal("target was not persisted")
	}
	repeated, err := module.CreateJob(ctx, client, command)
	if err != nil || repeated.Job.ID == created.Job.ID || repeated.Job.CanonicalRequest.TargetChannelID != first {
		t.Fatalf("repeated = %+v, %v", repeated, err)
	}
	other, err := module.CreateJob(intake.WithTargetChannel(t.Context(), second), client, command)
	if err != nil || other.Job.ID == created.Job.ID || other.Job.CanonicalRequest.TargetChannelID != second {
		t.Fatalf("other target = %+v, %v", other, err)
	}
	automatic, err := module.CreateJob(t.Context(), client, command)
	if err != nil || automatic.Job.ID == created.Job.ID || automatic.Job.CanonicalRequest.TargetChannelID != "" {
		t.Fatalf("automatic target = %+v, %v", automatic, err)
	}
}
