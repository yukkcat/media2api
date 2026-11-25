package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/yukkcat/media2api/internal/app"
	"github.com/yukkcat/media2api/internal/controlplane"
	"github.com/yukkcat/media2api/internal/media"
	postgresplatform "github.com/yukkcat/media2api/internal/platform/postgres"
	"github.com/yukkcat/media2api/internal/routing"
)

const maxRouteSimulationRequestBytes = 1 << 20

type routeSimulateConfig struct {
	TenantID        string
	ModelRevisionID string
	SelectionSeed   string
	RequestFile     string
}

type routeSimulationRequestDocument struct {
	Kind             media.Kind                 `json:"kind"`
	Operation        media.Operation            `json:"operation"`
	PublicModelID    string                     `json:"public_model_id"`
	Prompt           string                     `json:"prompt,omitempty"`
	NegativePrompt   string                     `json:"negative_prompt,omitempty"`
	InputArtifactIDs []string                   `json:"input_artifact_ids,omitempty"`
	MaskArtifactID   string                     `json:"mask_artifact_id,omitempty"`
	Output           routeOutputOptionsDocument `json:"output"`
	ProviderOptions  map[string]json.RawMessage `json:"provider_options,omitempty"`
}

type routeOutputOptionsDocument struct {
	Count           int     `json:"count"`
	Width           int     `json:"width,omitempty"`
	Height          int     `json:"height,omitempty"`
	AspectRatio     string  `json:"aspect_ratio,omitempty"`
	Quality         string  `json:"quality,omitempty"`
	DurationSeconds float64 `json:"duration_seconds,omitempty"`
}

func parseRouteSimulateConfig(args []string) (routeSimulateConfig, error) {
	var config routeSimulateConfig
	set := flag.NewFlagSet("media2api route simulate", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	set.StringVar(&config.TenantID, "tenant-id", "", "client-visible Tenant ID")
	set.StringVar(&config.ModelRevisionID, "model-revision-id", "", "client-visible Model Revision ID")
	set.StringVar(&config.SelectionSeed, "seed", "", "stable deterministic selection seed")
	set.StringVar(&config.RequestFile, "request-file", "", "Canonical Request JSON file")
	if err := set.Parse(args); err != nil {
		return routeSimulateConfig{}, err
	}
	if set.NArg() != 0 {
		return routeSimulateConfig{}, fmt.Errorf("unexpected arguments: %v", set.Args())
	}
	if strings.TrimSpace(config.SelectionSeed) == "" || config.SelectionSeed != strings.TrimSpace(config.SelectionSeed) {
		return routeSimulateConfig{}, fmt.Errorf("--seed must be non-empty and trimmed")
	}
	if strings.TrimSpace(config.RequestFile) == "" || config.RequestFile != strings.TrimSpace(config.RequestFile) {
		return routeSimulateConfig{}, fmt.Errorf("--request-file must be non-empty and trimmed")
	}
	_, err := controlplane.DecodeID(config.TenantID, controlplane.IDTenant)
	if err != nil {
		return routeSimulateConfig{}, fmt.Errorf("--tenant-id: %w", err)
	}
	_, err = controlplane.DecodeID(config.ModelRevisionID, controlplane.IDModelRevision)
	if err != nil {
		return routeSimulateConfig{}, fmt.Errorf("--model-revision-id: %w", err)
	}
	return config, nil
}

func runRouteSimulate(ctx context.Context, runtime app.Config, config routeSimulateConfig, output io.Writer) error {
	if runtime.DatabaseURL == "" {
		return fmt.Errorf("DATABASE_URL is required for Route simulation")
	}
	requestFile, err := os.Open(config.RequestFile)
	if err != nil {
		return fmt.Errorf("open Canonical Request file: %w", err)
	}
	defer func() { _ = requestFile.Close() }()
	request, err := decodeRouteSimulationRequest(requestFile)
	if err != nil {
		return err
	}

	pool, err := postgresplatform.OpenPool(ctx, runtime.DatabaseURL, postgresplatform.PoolConfig{
		MaxConnections:  1,
		MinConnections:  1,
		ConnectTimeout:  runtime.DatabaseConnectTimeout,
		ApplicationName: "media2api-route-simulate",
	})
	if err != nil {
		return err
	}
	defer func() { pool.Close() }()
	if err := postgresplatform.CheckExecutionSchema(ctx, pool); err != nil {
		return err
	}
	if err := postgresplatform.CheckProtocolTemplateSchema(ctx, pool); err != nil {
		return err
	}
	templateRepository, err := postgresplatform.NewProtocolTemplateRepository(pool)
	if err != nil {
		return err
	}
	catalog, err := templateRepository.LoadCatalog(ctx)
	if err != nil {
		return fmt.Errorf("load Provider Protocol Catalog: %w", err)
	}
	repository, err := postgresplatform.NewRoutingRepository(pool)
	if err != nil {
		return err
	}
	module, err := routing.NewModule(catalog, routing.DefaultModuleConfig())
	if err != nil {
		return err
	}
	simulator, err := controlplane.NewSimulator(module, repository)
	if err != nil {
		return err
	}
	simulation, err := simulator.Simulate(ctx, controlplane.SimulationRequest{
		TenantID:        config.TenantID,
		ModelRevisionID: config.ModelRevisionID,
		SelectionSeed:   config.SelectionSeed,
		Request:         request,
	})
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(simulation); err != nil {
		return fmt.Errorf("write Route simulation: %w", err)
	}
	return nil
}

func decodeRouteSimulationRequest(reader io.Reader) (media.Request, error) {
	if reader == nil {
		return media.Request{}, fmt.Errorf("Canonical Request reader is required")
	}
	payload, err := io.ReadAll(io.LimitReader(reader, maxRouteSimulationRequestBytes+1))
	if err != nil {
		return media.Request{}, fmt.Errorf("read Canonical Request file: %w", err)
	}
	if len(payload) > maxRouteSimulationRequestBytes {
		return media.Request{}, fmt.Errorf("Canonical Request file exceeds %d bytes", maxRouteSimulationRequestBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	var document routeSimulationRequestDocument
	if err := decoder.Decode(&document); err != nil {
		return media.Request{}, fmt.Errorf("decode Canonical Request file: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return media.Request{}, fmt.Errorf("decode Canonical Request file: multiple JSON values are not allowed")
		}
		return media.Request{}, fmt.Errorf("decode Canonical Request file trailing data: %w", err)
	}
	request := media.Request{
		RequestID:      "route-simulation",
		Kind:           document.Kind,
		Operation:      document.Operation,
		PublicModelID:  document.PublicModelID,
		Prompt:         document.Prompt,
		NegativePrompt: document.NegativePrompt,
		Output: media.OutputOptions{
			Count:           document.Output.Count,
			Width:           document.Output.Width,
			Height:          document.Output.Height,
			AspectRatio:     document.Output.AspectRatio,
			Quality:         document.Output.Quality,
			DurationSeconds: document.Output.DurationSeconds,
		},
		ProviderOptions: document.ProviderOptions,
	}
	for _, artifactID := range document.InputArtifactIDs {
		request.Inputs = append(request.Inputs, media.ArtifactReference{ArtifactID: artifactID})
	}
	if document.MaskArtifactID != "" {
		request.Mask = &media.ArtifactReference{ArtifactID: document.MaskArtifactID}
	}
	if err := request.Validate(); err != nil {
		return media.Request{}, fmt.Errorf("invalid Canonical Request file: %w", err)
	}
	return request, nil
}
