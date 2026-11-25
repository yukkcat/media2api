package geminiin

import (
	"bytes"
	"testing"

	generated "github.com/yukkcat/media2api/internal/generated/geminiimages"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	"github.com/yukkcat/media2api/internal/media"
)

func TestRenderContentBuildsGeminiCandidatesFromArtifacts(t *testing.T) {
	t.Parallel()

	first := []byte("first image")
	second := []byte("second image")
	inputTokens, outputTokens, totalTokens := int64(3), int64(7), int64(10)
	response, err := renderContent(jobcontrol.Job{
		Snapshot: intake.JobSnapshot{ID: "job_gemini"},
		Result:   &media.Result{TokenUsage: &media.TokenUsage{InputTokens: &inputTokens, OutputTokens: &outputTokens, TotalTokens: &totalTokens}},
	}, []jobcontrol.Artifact{
		{ID: "art_first", MediaType: "image/png", Bytes: first},
		{ID: "art_second", MediaType: "image/webp", Bytes: second},
	})
	if err != nil {
		t.Fatalf("renderContent() error = %v", err)
	}
	if response.ResponseId == nil || *response.ResponseId != "job_gemini" || len(response.Candidates) != 2 {
		t.Fatalf("response = %+v", response)
	}
	for index, want := range []struct {
		mediaType string
		payload   []byte
	}{{"image/png", first}, {"image/webp", second}} {
		candidate := response.Candidates[index]
		if candidate.Index != index || candidate.FinishReason != generated.STOP ||
			candidate.Content.Role == nil || *candidate.Content.Role != generated.ContentRoleModel ||
			len(candidate.Content.Parts) != 1 || candidate.Content.Parts[0].InlineData == nil ||
			candidate.Content.Parts[0].InlineData.MimeType != want.mediaType ||
			!bytes.Equal(candidate.Content.Parts[0].InlineData.Data, want.payload) {
			t.Fatalf("candidate %d = %+v", index, candidate)
		}
	}
	first[0] = 'X'
	if bytes.Equal(response.Candidates[0].Content.Parts[0].InlineData.Data, first) {
		t.Fatal("rendered candidate retained the Artifact byte slice")
	}
	if response.UsageMetadata == nil || response.UsageMetadata.PromptTokenCount == nil ||
		*response.UsageMetadata.PromptTokenCount != 3 || response.UsageMetadata.CandidatesTokenCount == nil ||
		*response.UsageMetadata.CandidatesTokenCount != 7 || response.UsageMetadata.TotalTokenCount == nil ||
		*response.UsageMetadata.TotalTokenCount != 10 {
		t.Fatalf("usage metadata = %+v", response.UsageMetadata)
	}
}

func TestRenderContentRejectsInvalidArtifactProjection(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		artifacts []jobcontrol.Artifact
	}{
		{name: "missing artifacts"},
		{name: "missing bytes", artifacts: []jobcontrol.Artifact{{ID: "art_missing", MediaType: "image/png"}}},
		{name: "missing media type", artifacts: []jobcontrol.Artifact{{ID: "art_missing", Bytes: []byte("image")}}},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if _, err := renderContent(jobcontrol.Job{}, test.artifacts); err == nil {
				t.Fatal("renderContent() succeeded")
			}
		})
	}
}
