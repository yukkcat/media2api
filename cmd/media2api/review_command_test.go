package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"
)

func TestParseReviewResumeConfig(t *testing.T) {
	t.Parallel()

	tenantID := "ten_" + ulid.Make().String()
	jobID := "job_" + ulid.Make().String()
	config, err := parseReviewResumeConfig([]string{
		"--tenant-id=" + tenantID,
		"--job-id=" + jobID,
		"--actor=operator-1",
		"--reason=adapter lookup repaired",
	})
	if err != nil {
		t.Fatalf("parseReviewResumeConfig() error = %v", err)
	}
	if config.TenantID != tenantID || config.JobID != jobID || config.Actor != "operator-1" ||
		config.Reason != "adapter lookup repaired" || config.databaseTenant != strings.TrimPrefix(tenantID, "ten_") ||
		config.databaseJob != strings.TrimPrefix(jobID, "job_") {
		t.Fatalf("parsed config = %+v", config)
	}
}

func TestParseReviewResumeConfigRejectsIncompleteOrUnsafeAuditInput(t *testing.T) {
	t.Parallel()

	tenantID := "ten_" + ulid.Make().String()
	jobID := "job_" + ulid.Make().String()
	tests := [][]string{
		nil,
		{"--tenant-id=" + tenantID, "--job-id=" + jobID, "--actor=operator-1"},
		{"--tenant-id=" + tenantID, "--job-id=" + jobID, "--actor= operator-1", "--reason=repaired"},
		{"--tenant-id=" + tenantID, "--job-id=" + jobID, "--actor=operator-1", "--reason= repaired"},
		{"--tenant-id=job_" + ulid.Make().String(), "--job-id=" + jobID, "--actor=operator-1", "--reason=repaired"},
		{"--tenant-id=" + tenantID, "--job-id=" + strings.TrimPrefix(jobID, "job_"), "--actor=operator-1", "--reason=repaired"},
		{"--tenant-id=" + tenantID, "--job-id=" + jobID, "--actor=operator-1", "--reason=repaired", "extra"},
	}
	for _, args := range tests {
		if _, err := parseReviewResumeConfig(args); err == nil {
			t.Fatalf("parseReviewResumeConfig(%v) expected an error", args)
		}
	}
}

func TestRunCommandReviewResumeValidatesDatabaseBeforeConnecting(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	args := []string{
		"review",
		"resume",
		"--tenant-id=ten_" + ulid.Make().String(),
		"--job-id=job_" + ulid.Make().String(),
		"--actor=operator-1",
		"--reason=adapter lookup repaired",
	}
	if code := runCommand(args, func(string) (string, bool) { return "", false }, &stdout, &stderr); code != 1 {
		t.Fatalf("runCommand() code = %d, want 1", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "DATABASE_URL is required") {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}

func TestRunCommandReviewRequiresResumeSubcommand(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	var stderr bytes.Buffer
	if code := runCommand([]string{"review"}, func(string) (string, bool) { return "", false }, &stdout, &stderr); code != 2 {
		t.Fatalf("runCommand() code = %d, want 2", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "review resume") {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
	}
}
