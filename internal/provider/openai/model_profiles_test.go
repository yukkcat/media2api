package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestDocumentedGPTImageModelsAcceptGenerateAndEditBoundaries(t *testing.T) {
	t.Parallel()
	for _, profile := range documentedImageModels.Profiles {
		for _, model := range profile.ModelIDs {
			for _, operation := range []media.Operation{media.OperationGenerate, media.OperationEdit} {
				t.Run(model+"/"+string(operation), func(t *testing.T) {
					snapshot := documentedModelSnapshot(model, operation)
					snapshot.Request.Prompt = strings.Repeat("图", 32000)
					snapshot.Request.Output.Count = 10
					if operation == media.OperationEdit {
						snapshot.Request.Inputs = make([]media.ArtifactReference, 16)
						for i := range snapshot.Request.Inputs {
							snapshot.Request.Inputs[i].ArtifactID = fmt.Sprintf("input-%d", i)
						}
					}
					sizes := [][2]int{{0, 0}, {1024, 1024}, {1536, 1024}, {1024, 1536}}
					if profile.Sizing.Kind == "custom" {
						sizes = append(sizes, [2]int{2048, 2048}, [2]int{3840, 2160}, [2]int{2160, 3840}, [2]int{640, 1024}, [2]int{3072, 1024}, [2]int{1024, 3072})
					}
					for _, size := range sizes {
						for _, quality := range append([]string{""}, profile.Qualities...) {
							snapshot.Request.Output.Width, snapshot.Request.Output.Height = size[0], size[1]
							snapshot.Request.Output.Quality = quality
							if decision := PlanSubmission(snapshot.Capability()); !decision.IsLossless() {
								t.Fatalf("size=%v quality=%s: %+v", size, quality, decision)
							}
						}
					}
				})
			}
		}
	}
}

func TestImageEncodingDoesNotDependOnModelSupportTables(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		model, quality string
		width, height  int
		allowed        bool
	}{
		{"gpt-image-1.5", "high", 2048, 2048, true},
		{"gpt-image-2", "max", 2048, 2048, true},
		{"gpt-image-2-2026-04-21", "xhigh", 2048, 2048, true},
		{"gpt-image-2.5-flare", "max", 2048, 2048, true},
		{"gpt-image-2.5-sunburst-2026-09-08", "xhigh", 3840, 2160, true},
		{"relay/gpt-image-2", "max", 512, 512, true},
		{"gpt-image-2-unknown", "max", 512, 512, true},
		{"gpt-image-2.5-flare-unknown", "max", 512, 512, true},
		{"dall-e-2", "standard", 512, 512, true},
	} {
		for _, operation := range []media.Operation{media.OperationGenerate, media.OperationEdit} {
			snapshot := documentedModelSnapshot(test.model, operation)
			snapshot.Request.PublicModelID = "gpt-image-2.5-flare"
			snapshot.Request.Output = media.OutputOptions{Count: 1, Width: test.width, Height: test.height, Quality: test.quality}
			if decision := PlanSubmission(snapshot.Capability()); decision.IsLossless() != test.allowed {
				t.Errorf("%s/%s output=%+v decision=%+v", test.model, operation, snapshot.Request.Output, decision)
			}
		}
	}
}

func TestDocumentedGPTImageGenerationAndEditWireFormats(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		model, quality string
		operation      media.Operation
		width, height  int
		inputs         int
	}{
		{"gpt-image-2.6-sunburst", "max", media.OperationGenerate, 3840, 2160, 0},
		{"gpt-image-2.6-flare", "xhigh", media.OperationGenerate, 2160, 3840, 0},
		{"gpt-image-2", "high", media.OperationGenerate, 2048, 2048, 0},
		{"gpt-image-2.5-sunburst", "max", media.OperationGenerate, 3840, 2160, 0},
		{"gpt-image-2.5-flare-2026-09-08", "xhigh", media.OperationGenerate, 2160, 3840, 0},
		{"gpt-image-1.5", "high", media.OperationEdit, 1024, 1024, 1},
		{"gpt-image-2", "medium", media.OperationEdit, 2048, 2048, 1},
		{"gpt-image-2.6-sunburst", "max", media.OperationEdit, 3840, 2160, 2},
		{"gpt-image-2.6-flare", "xhigh", media.OperationEdit, 2160, 3840, 2},
		{"gpt-image-2.5-sunburst-2026-09-08", "max", media.OperationEdit, 3840, 2160, 2},
		{"gpt-image-2.5-flare", "xhigh", media.OperationEdit, 2160, 3840, 2},
	} {
		t.Run(test.model+"/"+string(test.operation), func(t *testing.T) {
			expected := map[string]string{
				"model": test.model, "prompt": "draw a lake", "n": "1", "quality": test.quality,
				"size": fmt.Sprintf("%dx%d", test.width, test.height), "background": "transparent", "output_format": "webp", "output_compression": "75", "user": "example-user",
			}
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("Idempotency-Key") == "" {
					t.Error("missing provider authentication or idempotency key")
				}
				actual := make(map[string]string)
				if test.operation == media.OperationGenerate {
					if r.URL.Path != "/images/generations" {
						t.Errorf("generation path=%s", r.URL.Path)
					}
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					for name, value := range body {
						actual[name] = fmt.Sprint(value)
					}
				} else {
					if r.URL.Path != "/images/edits" {
						t.Errorf("edit path=%s", r.URL.Path)
					}
					if err := r.ParseMultipartForm(1 << 20); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					defer func() {
						if err := r.MultipartForm.RemoveAll(); err != nil {
							t.Errorf("close test resource: %v", err)
						}
					}()
					for name, values := range r.MultipartForm.Value {
						if len(values) != 1 {
							t.Errorf("duplicate scalar %s", name)
						}
						actual[name] = values[0]
					}
					field := "image"
					if test.inputs > 1 {
						field = "image[]"
					}
					if len(r.MultipartForm.File[field]) != test.inputs || len(r.MultipartForm.File["mask"]) != 1 || len(r.MultipartForm.File) != 2 {
						t.Errorf("wrong edit file fields: %+v", r.MultipartForm.File)
					}
					for i, header := range r.MultipartForm.File[field] {
						file, err := header.Open()
						if err != nil {
							t.Error(err)
							continue
						}
						data, _ := io.ReadAll(file)
						_ = file.Close()
						if string(data) != "input-"+strconv.Itoa(i) {
							t.Errorf("reference %d was reordered or changed", i)
						}
					}
				}
				if !reflect.DeepEqual(actual, expected) {
					t.Errorf("wire fields=%v want=%v", actual, expected)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":[{"b64_json":"aW1hZ2U="}]}`))
			}))
			defer server.Close()
			executor := newTestExecutor(t, server.URL, Config{InputResolver: inputResolverFunc(func(_ context.Context, _ provider.ExecutionSnapshot, ref media.ArtifactReference) (Input, error) {
				return Input{Reader: io.NopCloser(strings.NewReader(ref.ArtifactID)), MediaType: "image/png", Filename: "source.png"}, nil
			})})
			snapshot := documentedModelSnapshot(test.model, test.operation)
			snapshot.Request.Output.Width, snapshot.Request.Output.Height, snapshot.Request.Output.Quality = test.width, test.height, test.quality
			snapshot.Request.ProviderOptions = options(map[string]any{"background": "transparent", "output_format": "webp", "output_compression": 75, "user": "example-user"})
			if test.operation == media.OperationEdit {
				snapshot.Request.Inputs = make([]media.ArtifactReference, test.inputs)
				for i := range snapshot.Request.Inputs {
					snapshot.Request.Inputs[i].ArtifactID = "input-" + strconv.Itoa(i)
				}
				snapshot.Request.Mask = &media.ArtifactReference{ArtifactID: "mask"}
			}
			result := executor.Submit(context.Background(), snapshot)
			if result.Disposition != provider.SubmissionCompleted || calls.Load() != 1 {
				t.Fatalf("submission=%+v failure=%+v calls=%d", result, result.Failure, calls.Load())
			}
			for _, output := range result.Completion.Outputs {
				if output.Inline != nil {
					_ = output.Inline.Close()
				}
			}
		})
	}
}

func documentedModelSnapshot(model string, operation media.Operation) provider.ExecutionSnapshot {
	snapshot := testSnapshot(operation)
	snapshot.UpstreamModelID = model
	if operation != media.OperationGenerate {
		snapshot.Request.Inputs = []media.ArtifactReference{{ArtifactID: "reference-image"}}
	}
	return snapshot
}
