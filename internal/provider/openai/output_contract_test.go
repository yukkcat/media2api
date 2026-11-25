package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/artifact"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
	"github.com/yukkcat/media2api/internal/provider/httpx"
)

func TestGenerationOutputWithoutRelayMIMEReachesImageValidator(t *testing.T) {
	t.Parallel()
	canvas := image.NewRGBA(image.Rect(0, 0, 4, 2))
	var pngBytes, jpegBytes bytes.Buffer
	if err := png.Encode(&pngBytes, canvas); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&jpegBytes, canvas, nil); err != nil {
		t.Fatal(err)
	}
	// 4x2 red lossless WebP, encoded by FFmpeg/libwebp.
	webpBytes, err := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvA0AAAAcQ9Y/+ByKi/wEA")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, format, mime string
		content            []byte
		declaredMIME       string
		reject             bool
	}{
		{"default png", "", "image/png", pngBytes.Bytes(), "", false},
		{"png", "png", "image/png", pngBytes.Bytes(), "", false},
		{"jpeg", "jpeg", "image/jpeg", jpegBytes.Bytes(), "", false},
		{"webp", "webp", "image/webp", webpBytes, "", false},
		{"wrong bytes", "jpeg", "image/jpeg", pngBytes.Bytes(), "", true},
		{"relay cannot override requested format", "jpeg", "image/jpeg", pngBytes.Bytes(), "image/png", true},
		{"relay mime without requested format", "", "image/jpeg", jpegBytes.Bytes(), "image/jpeg", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				if test.format != "" && body["output_format"] != test.format {
					t.Errorf("output_format = %v, want %s", body["output_format"], test.format)
				}
				if _, exists := body["response_format"]; exists {
					t.Error("generation invented a response_format parameter")
				}
				w.Header().Set("Content-Type", "application/json")
				item := map[string]string{"b64_json": base64.StdEncoding.EncodeToString(test.content)}
				if test.declaredMIME != "" {
					item["mime_type"] = test.declaredMIME
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"created": 1,
					"data":    []map[string]string{item},
					"usage":   map[string]int{"input_tokens": 13, "output_tokens": 21, "total_tokens": 34},
				})
			}))
			defer server.Close()
			snapshot := testSnapshot(media.OperationGenerate)
			snapshot.UpstreamModelID = "gpt-image-1.5"
			if test.format != "" {
				encoded, _ := json.Marshal(test.format)
				snapshot.Request.ProviderOptions = map[string]json.RawMessage{"output_format": encoded}
			}
			result := newTestExecutor(t, server.URL, Config{}).Submit(context.Background(), snapshot)
			if result.Disposition != provider.SubmissionCompleted || result.Completion == nil {
				t.Fatalf("submission = %+v", result)
			}
			output := result.Completion.Outputs[0]
			defer func() {
				if err := output.Inline.Close(); err != nil {
					t.Errorf("close test resource: %v", err)
				}
			}()
			content, err := io.ReadAll(output.Inline)
			if err != nil || !bytes.Equal(content, test.content) || output.MediaType != test.mime {
				t.Fatalf("image bytes/MIME = %s, read error = %v", output.MediaType, err)
			}
			validator, err := artifact.NewImageValidator(artifact.ImageValidatorConfig{MaxPixels: 100, MaxDimension: 10})
			if err != nil {
				t.Fatal(err)
			}
			metadata, err := validator.Validate(context.Background(), media.KindImage, output.MediaType, bytes.NewReader(content), int64(len(content)))
			if test.reject {
				if err == nil {
					t.Fatal("published image bytes that do not match the requested format")
				}
				return
			}
			if err != nil || metadata.MediaType != test.mime || metadata.Width != 4 || metadata.Height != 2 {
				t.Fatalf("artifact validation = %+v, error = %v", metadata, err)
			}
			if result.Completion.Usage != (media.Usage{}) {
				t.Fatalf("generic usage duplicated token counts: %+v", result.Completion.Usage)
			}
		})
	}
}

func TestImageUsageReadsOnlyOfficialTokenFields(t *testing.T) {
	t.Parallel()
	token := func(value int64) *int64 { return &value }
	for _, test := range []struct {
		name, usage string
		want        *media.TokenUsage
	}{
		{"official", `{"input_tokens":13,"output_tokens":21,"total_tokens":34}`, &media.TokenUsage{InputTokens: token(13), OutputTokens: token(21), TotalTokens: token(34)}},
		{"legacy unit fields ignored", `{"input_units":3,"output_units":7}`, nil},
		{"official zero wins", `{"input_tokens":0,"output_tokens":0,"input_units":3,"output_units":7}`, &media.TokenUsage{InputTokens: token(0), OutputTokens: token(0)}},
		{"mixed presence", `{"input_tokens":5,"output_units":7}`, &media.TokenUsage{InputTokens: token(5)}},
		{"negative is not persisted", `{"input_tokens":-1,"output_tokens":-2}`, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			executor := newTestExecutor(t, "https://api.example/v1", Config{})
			exchange := httpx.Exchange{StatusCode: http.StatusOK, Body: []byte(`{"data":[{"b64_json":"YQ=="}],"usage":` + test.usage + `}`)}
			result := executor.submitResponseOutcome(exchange, testSnapshot(media.OperationGenerate))
			if result.Completion == nil {
				t.Fatalf("submission = %+v", result)
			}
			defer func() {
				if err := result.Completion.Outputs[0].Inline.Close(); err != nil {
					t.Errorf("close test resource: %v", err)
				}
			}()
			if result.Completion.Usage != (media.Usage{}) {
				t.Fatalf("generic usage duplicated token counts: %+v", result.Completion.Usage)
			}
			if !reflect.DeepEqual(result.Completion.TokenUsage, test.want) {
				t.Fatalf("token usage = %+v, want %+v", result.Completion.TokenUsage, test.want)
			}
		})
	}
}
