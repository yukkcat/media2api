// Package echo is an external-plugin-shaped Client Protocol example.
package echo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

type Client struct{}

func New() Client { return Client{} }

func (Client) Manifest() plugin.Manifest {
	return plugin.Manifest{
		Key:           plugin.PluginKey{Kind: plugin.PluginKindClient, ID: "echo-images", Version: "1.0.0"},
		APIVersion:    plugin.APIVersionV1,
		SchemaVersion: plugin.SchemaVersionV1,
		Name:          "Echo Images Client",
		Description:   "Deterministic external client protocol example",
		Capabilities:  []string{"image.generate", "response.artifact"},
		Lifecycle:     plugin.LifecyclePublished,
	}
}

func (Client) IsClientPlugin() {}

type requestBody struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Count  int    `json:"count"`
}

func (Client) Decode(_ context.Context, inbound plugin.InboundRequest) (plugin.DecodedRequest, error) {
	if inbound.Method != "POST" {
		return plugin.DecodedRequest{}, fmt.Errorf("echo client requires POST")
	}
	var body requestBody
	if err := json.NewDecoder(inbound.Body).Decode(&body); err != nil {
		return plugin.DecodedRequest{}, fmt.Errorf("decode echo request: %w", err)
	}
	if body.Count == 0 {
		body.Count = 1
	}
	request := media.Request{
		Kind:          media.KindImage,
		Operation:     media.OperationGenerate,
		PublicModelID: body.Model,
		Prompt:        body.Prompt,
		Output:        media.OutputOptions{Count: body.Count},
	}
	if err := request.Validate(); err != nil {
		return plugin.DecodedRequest{}, fmt.Errorf("echo canonical request: %w", err)
	}
	return plugin.DecodedRequest{Request: request, ResponseMode: "sync"}, nil
}

func (Client) Render(_ context.Context, input plugin.RenderInput) (plugin.OutboundResponse, error) {
	if err := input.Validate(); err != nil {
		return plugin.OutboundResponse{}, fmt.Errorf("echo render input: %w", err)
	}
	statusCode := 200
	if input.Status != "completed" {
		statusCode = 202
	}
	response := struct {
		JobID     string           `json:"job_id"`
		Status    string           `json:"status"`
		Artifacts []media.Artifact `json:"artifacts,omitempty"`
		Problem   *plugin.Problem  `json:"problem,omitempty"`
	}{JobID: input.JobID, Status: input.Status, Problem: input.Problem}
	if input.Result != nil {
		response.Artifacts = input.Result.Artifacts
	}
	body, err := json.Marshal(response)
	if err != nil {
		return plugin.OutboundResponse{}, fmt.Errorf("encode echo response: %w", err)
	}
	return plugin.OutboundResponse{StatusCode: statusCode, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

var _ plugin.Client = Client{}
