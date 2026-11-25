// Package pluginbridge connects the public v1 Client contract to the
// host-owned Intake and Job Control seams.
//
// A Client plugin is a protocol adapter only. It cannot choose a tenant,
// credential, route, or Artifact delivery location. The
// bridge freezes those host decisions at the boundary and keeps the public
// SDK's image-only contract separate from Core's internal model.
package pluginbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/yukkcat/media2api/internal/domain/job"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/jobcontrol"
	coremedia "github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/sdk/media"
	"github.com/yukkcat/media2api/sdk/plugin"
)

var (
	// ErrNilClient is returned when a bridge is constructed without a public
	// Client implementation, including a typed-nil value hidden in an
	// interface.
	ErrNilClient = errors.New("plugin bridge client is nil")

	// ErrClientResponseTooLarge is returned when a Client produces more bytes
	// than the host response policy permits. The plugin stream is closed before
	// this error is returned.
	ErrClientResponseTooLarge = errors.New("plugin client response exceeds host limit")
)

// ErrResponseTooLarge is kept as a descriptive alias for callers that do not
// need to distinguish the Client-specific name.
var ErrResponseTooLarge = ErrClientResponseTooLarge

const (
	defaultMaxClientResponseBytes int64 = 16 << 20
	defaultClientProtocol               = intake.ClientProtocolCustom
)

// ClientConfig controls the host-owned identity and small resource policy
// used by one exact Client revision. It is configuration, not a permission
// grant: a plugin still cannot access any Core handle through this bridge.
//
// Protocol and TemplateRevision form the frozen Client Protocol identity.
// When Protocol is omitted, CUSTOM is used; a CUSTOM template revision then
// defaults to the public manifest version. AdapterRevision defaults to a
// collision-resistant plugin/<id>/<version> value.
type ClientConfig struct {
	Protocol         string
	AdapterRevision  string
	TemplateRevision string
	DefaultDelivery  intake.Delivery
	MaxResponseBytes int64
}

// Client wraps one validated public SDK Client. It is safe to share between
// concurrent requests when the delegate itself is safe, as required by the
// public Client contract.
type Client struct {
	delegate plugin.Client
	manifest plugin.Manifest
	identity intake.ClientProtocolIdentity
	config   ClientConfig
}

// DecodeResult contains the host command and the response mode selected by
// the public Client. ResponseMode is descriptive; the host remains
// responsible for deciding whether to wait synchronously or return a Job.
type DecodeResult struct {
	Command      intake.CreateCommand
	ResponseMode string
	// Decoded is a defensive copy of the public result and is useful to
	// adapters that need to retain non-persisted mode information.
	Decoded plugin.DecodedRequest
}

// NewClient validates and wraps a public Client using the default host
// policy. It is intended for trusted startup registration.
func NewClient(delegate plugin.Client) (*Client, error) {
	return NewClientWithConfig(delegate, ClientConfig{})
}

// NewClientWithConfig validates and wraps a public Client with an explicit
// host policy. The manifest is read once and frozen so a stateful delegate
// cannot change the identity after registration.
func NewClientWithConfig(delegate plugin.Client, config ClientConfig) (*Client, error) {
	if isNilClient(delegate) {
		return nil, ErrNilClient
	}
	manifest := delegate.Manifest()
	if err := manifest.Validate(); err != nil {
		return nil, fmt.Errorf("client manifest: %w", err)
	}
	if err := validatePluginManifestBoundary(manifest); err != nil {
		return nil, fmt.Errorf("client manifest: %w", err)
	}
	if manifest.Key.Kind != plugin.PluginKindClient {
		return nil, fmt.Errorf("client manifest has non-client kind %q", manifest.Key.Kind)
	}
	// A draft revision is not executable. Retired revisions remain valid here
	// because historical Jobs can still require their renderer.
	if manifest.Lifecycle != plugin.LifecyclePublished && manifest.Lifecycle != plugin.LifecycleRetired {
		return nil, fmt.Errorf("client manifest lifecycle %q cannot be executed", manifest.Lifecycle)
	}

	normalized, identity, err := normalizeClientConfig(manifest, config)
	if err != nil {
		return nil, err
	}
	manifest = plugin.CloneManifest(manifest)
	return &Client{
		delegate: delegate,
		manifest: manifest,
		identity: identity,
		config:   normalized,
	}, nil
}

// WrapClient is an alias for NewClient that reads naturally at trusted
// registration sites.
func WrapClient(delegate plugin.Client) (*Client, error) { return NewClient(delegate) }

// Delegate returns the wrapped public Client. Callers should use the bridge
// methods rather than bypassing its boundary checks.
func (c *Client) Delegate() plugin.Client {
	if c == nil {
		return nil
	}
	return c.delegate
}

// Manifest returns the frozen public manifest. All mutable metadata is
// copied on every call.
func (c *Client) Manifest() plugin.Manifest {
	if c == nil {
		return plugin.Manifest{}
	}
	manifest := c.manifest
	manifest = plugin.CloneManifest(manifest)
	return manifest
}

// Identity returns the exact Client Protocol identity frozen at construction.
func (c *Client) Identity() intake.ClientProtocolIdentity {
	if c == nil {
		return intake.ClientProtocolIdentity{}
	}
	return c.identity
}

// Config returns a copy of the host policy bound to this bridge.
func (c *Client) Config() ClientConfig {
	if c == nil {
		return ClientConfig{}
	}
	return c.config
}

// IsClientPlugin lets the bridge itself satisfy the public marker interface
// when a trusted catalog wants to expose it as a Client value.
func (*Client) IsClientPlugin() {}

// Decode performs the public SDK Decode call with host boundary validation.
// It does not create a Job; use DecodeCommand for the Core-facing conversion.
func (c *Client) Decode(ctx context.Context, inbound plugin.InboundRequest) (plugin.DecodedRequest, error) {
	if err := clientContextErr(ctx); err != nil {
		return plugin.DecodedRequest{}, err
	}
	if c == nil || isNilClient(c.delegate) {
		return plugin.DecodedRequest{}, ErrNilClient
	}
	if c.manifest.Lifecycle != plugin.LifecyclePublished {
		return plugin.DecodedRequest{}, fmt.Errorf("client manifest lifecycle %q cannot accept new requests", c.manifest.Lifecycle)
	}
	if err := validateClientInbound(inbound); err != nil {
		return plugin.DecodedRequest{}, err
	}
	decoded, err := c.delegate.Decode(ctx, inbound)
	if err != nil {
		if contextError(err) {
			return plugin.DecodedRequest{}, err
		}
		return plugin.DecodedRequest{}, clientPluginError("decode", err)
	}
	if err := clientContextErr(ctx); err != nil {
		return plugin.DecodedRequest{}, err
	}
	if err := decoded.Validate(); err != nil {
		return plugin.DecodedRequest{}, fmt.Errorf("client decode result: %w", err)
	}
	if decoded.Request.ImageContract != nil && !c.manifest.HasCapability(plugin.CapabilityImageRequest) {
		return plugin.DecodedRequest{}, fmt.Errorf("client plugin has not declared this image request contract version")
	}
	if err := validateClientDecodedBoundary(decoded); err != nil {
		return plugin.DecodedRequest{}, fmt.Errorf("client decode result: %w", err)
	}
	return cloneDecodedRequest(decoded), nil
}

// DecodeCommand invokes Decode and converts the public canonical request to
// an Intake command. Intake assigns a fresh server-side submission identity
// for every accepted request.
func (c *Client) DecodeCommand(ctx context.Context, inbound plugin.InboundRequest) (DecodeResult, error) {
	if err := clientContextErr(ctx); err != nil {
		return DecodeResult{}, err
	}
	if c == nil {
		return DecodeResult{}, ErrNilClient
	}
	decoded, err := c.Decode(ctx, inbound)
	if err != nil {
		return DecodeResult{}, err
	}
	request, err := toInternalClientRequest(decoded.Request)
	if err != nil {
		return DecodeResult{}, fmt.Errorf("client canonical request: %w", err)
	}
	command := intake.CreateCommand{
		ClientProtocol:   c.identity,
		CanonicalRequest: request,
		Delivery:         c.config.DefaultDelivery,
	}
	if err := clientContextErr(ctx); err != nil {
		return DecodeResult{}, err
	}
	return DecodeResult{
		Command:      command,
		ResponseMode: decoded.ResponseMode,
		Decoded:      cloneDecodedRequest(decoded),
	}, nil
}

// Render validates and invokes the public renderer, then eagerly transfers
// the bounded response into a host-owned buffer. Eager transfer makes stream
// ownership unambiguous: the plugin body is always closed before this method
// returns, and an oversized response cannot remain open in a worker.
func (c *Client) Render(ctx context.Context, input plugin.RenderInput) (plugin.OutboundResponse, error) {
	if err := clientContextErr(ctx); err != nil {
		return plugin.OutboundResponse{}, err
	}
	if c == nil || isNilClient(c.delegate) {
		return plugin.OutboundResponse{}, ErrNilClient
	}
	if err := validateClientRenderInput(input); err != nil {
		return plugin.OutboundResponse{}, err
	}
	if input.Result != nil && input.Result.ImageContract != nil && !c.manifest.HasCapability(plugin.CapabilityImageResult) {
		return plugin.OutboundResponse{}, fmt.Errorf("client plugin has not declared this image result contract version")
	}
	response, err := c.delegate.Render(ctx, cloneRenderInput(input))
	if err != nil {
		closeClientResponse(response)
		if contextError(err) {
			return plugin.OutboundResponse{}, err
		}
		return plugin.OutboundResponse{}, clientPluginError("render", err)
	}
	if err := clientContextErr(ctx); err != nil {
		closeClientResponse(response)
		return plugin.OutboundResponse{}, err
	}
	if err := response.Validate(); err != nil {
		closeClientResponse(response)
		return plugin.OutboundResponse{}, fmt.Errorf("client render response: %w", err)
	}
	return c.bufferClientResponse(ctx, response)
}

// RenderJob maps a host Job and optional Artifact projection to the public
// Render contract. The projection argument is metadata-only from the SDK's
// perspective: internal URL and Bytes fields are deliberately discarded.
// A non-nil problem overrides the host's derived failure/pending problem and
// is still validated at the bridge boundary.
func (c *Client) RenderJob(
	ctx context.Context,
	source jobcontrol.Job,
	projected []jobcontrol.Artifact,
	problem *plugin.Problem,
) (plugin.OutboundResponse, error) {
	if err := clientContextErr(ctx); err != nil {
		return plugin.OutboundResponse{}, err
	}
	if c == nil || isNilClient(c.delegate) {
		return plugin.OutboundResponse{}, ErrNilClient
	}
	input, err := toPluginRenderInput(c.identity, source, projected, problem)
	if err != nil {
		return plugin.OutboundResponse{}, err
	}
	return c.Render(ctx, input)
}

// RenderJobDefault is a convenience for callers that want to use the
// Artifact metadata already attached to the Job and derive its Problem.
func (c *Client) RenderJobDefault(ctx context.Context, source jobcontrol.Job) (plugin.OutboundResponse, error) {
	return c.RenderJob(ctx, source, nil, nil)
}

func normalizeClientConfig(manifest plugin.Manifest, config ClientConfig) (ClientConfig, intake.ClientProtocolIdentity, error) {
	config.Protocol = strings.TrimSpace(config.Protocol)
	config.AdapterRevision = strings.TrimSpace(config.AdapterRevision)
	config.TemplateRevision = strings.TrimSpace(config.TemplateRevision)
	if config.Protocol == "" {
		config.Protocol = defaultClientProtocol
	}
	if config.AdapterRevision == "" {
		config.AdapterRevision = "plugin/" + manifest.Key.ID + "/" + manifest.Key.Version
	}
	if config.Protocol == intake.ClientProtocolCustom && config.TemplateRevision == "" {
		config.TemplateRevision = manifest.Key.Version
	}
	if config.DefaultDelivery == "" {
		config.DefaultDelivery = intake.DeliveryArtifact
	}
	if !config.DefaultDelivery.Valid() {
		return ClientConfig{}, intake.ClientProtocolIdentity{}, fmt.Errorf("client default delivery %q is invalid", config.DefaultDelivery)
	}
	if config.MaxResponseBytes == 0 {
		config.MaxResponseBytes = defaultMaxClientResponseBytes
	}
	if config.MaxResponseBytes < 1 {
		return ClientConfig{}, intake.ClientProtocolIdentity{}, fmt.Errorf("client max response bytes must be positive")
	}
	identity := intake.ClientProtocolIdentity{
		Protocol:         config.Protocol,
		AdapterRevision:  config.AdapterRevision,
		TemplateRevision: config.TemplateRevision,
	}
	if err := identity.Validate(); err != nil {
		return ClientConfig{}, intake.ClientProtocolIdentity{}, fmt.Errorf("client protocol identity: %w", err)
	}
	return config, identity, nil
}

func validateClientInbound(inbound plugin.InboundRequest) error {
	if err := inbound.Validate(); err != nil {
		return fmt.Errorf("client inbound request: %w", err)
	}
	if err := validatePluginToken("inbound method", inbound.Method, false); err != nil {
		return err
	}
	if err := validateClientPath(inbound.Path); err != nil {
		return err
	}
	if isNilClientReader(inbound.Body) {
		return fmt.Errorf("client inbound body reader is nil")
	}
	if inbound.ContentType != "" {
		if len(inbound.ContentType) > 256 || !utf8.ValidString(inbound.ContentType) || strings.ContainsAny(inbound.ContentType, "\r\n") {
			return fmt.Errorf("inbound content type is invalid")
		}
		if _, _, err := mime.ParseMediaType(inbound.ContentType); err != nil {
			return fmt.Errorf("inbound content type is invalid: %w", err)
		}
	}
	return nil
}

func validateClientPath(path string) error {
	if path == "" || !strings.HasPrefix(path, "/") || len(path) > 4096 || !utf8.ValidString(path) {
		return fmt.Errorf("inbound path is invalid")
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return fmt.Errorf("inbound path cannot contain control characters")
	}
	return nil
}

func validateClientDecodedBoundary(decoded plugin.DecodedRequest) error {
	if err := validatePluginToken("response mode", decoded.ResponseMode, false); err != nil {
		return err
	}
	if decoded.Request.Kind != media.KindImage {
		return fmt.Errorf("public Client v1 supports image requests only (got %q)", decoded.Request.Kind)
	}
	for index, input := range decoded.Request.Inputs {
		if err := validatePluginToken(fmt.Sprintf("input Artifact %d ID", index), input.ArtifactID, false); err != nil {
			return err
		}
	}
	if decoded.Request.Mask != nil {
		if err := validatePluginToken("mask Artifact ID", decoded.Request.Mask.ArtifactID, false); err != nil {
			return err
		}
	}
	return validateClientProviderOptions(decoded.Request.ProviderOptions)
}

func validateClientProviderOptions(options map[string]json.RawMessage) error {
	for name, value := range options {
		if err := validatePluginToken("provider option name", name, false); err != nil {
			return err
		}
		if len(value) == 0 || !json.Valid(value) {
			return fmt.Errorf("provider option %q must contain valid JSON", name)
		}
	}
	return nil
}

// toInternalClientRequest copies the public request into Core's image-first
// model. RequestID remains empty because Intake assigns it transactionally.
func toInternalClientRequest(request media.Request) (coremedia.Request, error) {
	if err := request.Validate(); err != nil {
		return coremedia.Request{}, err
	}
	if err := validateClientDecodedBoundary(plugin.DecodedRequest{Request: request, ResponseMode: "mode"}); err != nil {
		return coremedia.Request{}, err
	}
	if request.ImageContract != nil {
		return coremedia.RequestFromImageContract(*request.ImageContract)
	}
	inputs := make([]coremedia.ArtifactReference, len(request.Inputs))
	for index, input := range request.Inputs {
		inputs[index] = coremedia.ArtifactReference{ArtifactID: input.ArtifactID}
	}
	var mask *coremedia.ArtifactReference
	if request.Mask != nil {
		value := coremedia.ArtifactReference{ArtifactID: request.Mask.ArtifactID}
		mask = &value
	}
	converted := coremedia.Request{
		Kind:            coremedia.KindImage,
		Operation:       coremedia.Operation(request.Operation),
		PublicModelID:   request.PublicModelID,
		Prompt:          request.Prompt,
		NegativePrompt:  request.NegativePrompt,
		Inputs:          inputs,
		Mask:            mask,
		Output:          coremedia.OutputOptions{Count: request.Output.Count, Width: request.Output.Width, Height: request.Output.Height, AspectRatio: request.Output.AspectRatio, Quality: request.Output.Quality},
		ProviderOptions: cloneClientRawOptions(request.ProviderOptions),
	}
	if err := converted.ValidatePayload(); err != nil {
		return coremedia.Request{}, err
	}
	return converted, nil
}

func toPluginRenderInput(identity intake.ClientProtocolIdentity, source jobcontrol.Job, projected []jobcontrol.Artifact, explicit *plugin.Problem) (plugin.RenderInput, error) {
	if err := identity.Validate(); err != nil {
		return plugin.RenderInput{}, fmt.Errorf("render Client Protocol identity: %w", err)
	}
	if err := source.Snapshot.ClientProtocol.Validate(); err != nil {
		return plugin.RenderInput{}, fmt.Errorf("Job Client Protocol identity: %w", err)
	}
	if source.Snapshot.ClientProtocol != identity {
		return plugin.RenderInput{}, fmt.Errorf("Job Client Protocol identity does not match Client bridge identity")
	}
	jobID := strings.TrimSpace(source.Snapshot.ID)
	if err := validatePluginToken("render Job ID", jobID, false); err != nil {
		return plugin.RenderInput{}, err
	}
	status, terminal := clientRenderStatus(source.Snapshot.Status)
	if status == "" {
		return plugin.RenderInput{}, fmt.Errorf("unsupported Job status %q", source.Snapshot.Status)
	}
	if terminal == "completed" {
		if source.Result == nil {
			return plugin.RenderInput{}, fmt.Errorf("succeeded Job has no durable result")
		}
		result, err := toPluginResult(*source.Result, projected, source.Artifacts)
		if err != nil {
			return plugin.RenderInput{}, err
		}
		return plugin.RenderInput{JobID: jobID, Status: status, Result: &result}, nil
	}
	derived := explicit
	if derived == nil {
		derived = problemForJob(source, status)
	} else {
		copy := *derived
		derived = &copy
	}
	if err := validateClientProblemBoundary(derived); err != nil {
		return plugin.RenderInput{}, err
	}
	return plugin.RenderInput{JobID: jobID, Status: status, Problem: derived}, nil
}

func clientRenderStatus(status job.Status) (string, string) {
	switch status {
	case job.StatusSucceeded:
		return "completed", "completed"
	case job.StatusFailed:
		return "failed", "failed"
	case job.StatusCanceled:
		return "canceled", "canceled"
	case job.StatusCreated, job.StatusPreparingInputs, job.StatusQueued,
		job.StatusRunning, job.StatusProviderPending, job.StatusStoringArtifacts,
		job.StatusFinalizing, job.StatusRetryWait, job.StatusReconciling,
		job.StatusReviewRequired, job.StatusCancelRequested:
		return "pending", "pending"
	default:
		return "", ""
	}
}

func toPluginResult(source coremedia.Result, projected, fallback []jobcontrol.Artifact) (media.Result, error) {
	result := media.Result{Usage: media.Usage{InputUnits: source.Usage.InputUnits, OutputUnits: source.Usage.OutputUnits}, TokenUsage: clientTokenUsage(source.TokenUsage), Warnings: append([]string(nil), source.Warnings...)}
	result.ImageContract = coremedia.CloneImageResult(source.ImageContract)
	for index, warning := range result.Warnings {
		if err := validatePluginText(fmt.Sprintf("result warning %d", index), warning, false); err != nil {
			return media.Result{}, err
		}
	}
	if err := result.Usage.Validate(); err != nil {
		return media.Result{}, err
	}
	if err := result.TokenUsage.Validate(); err != nil {
		return media.Result{}, err
	}
	metadata := projected
	if len(metadata) == 0 {
		metadata = fallback
	}
	if len(metadata) != 0 {
		result.Artifacts = make([]media.Artifact, 0, len(metadata))
		known := make(map[string]coremedia.ArtifactResult, len(source.Artifacts))
		for _, artifact := range source.Artifacts {
			known[artifact.ArtifactID] = artifact
		}
		for index, artifact := range metadata {
			if _, ok := known[artifact.ID]; !ok && len(source.Artifacts) != 0 {
				return media.Result{}, fmt.Errorf("projected Artifact %q is not part of the durable result", artifact.ID)
			}
			converted, err := toPluginArtifact(artifact)
			if err != nil {
				return media.Result{}, fmt.Errorf("projected Artifact %d: %w", index, err)
			}
			result.Artifacts = append(result.Artifacts, converted)
		}
	} else {
		result.Artifacts = make([]media.Artifact, len(source.Artifacts))
		for index, artifact := range source.Artifacts {
			converted, err := toPluginArtifactResult(artifact)
			if err != nil {
				return media.Result{}, fmt.Errorf("result Artifact %d: %w", index, err)
			}
			result.Artifacts[index] = converted
		}
	}
	if err := result.Validate(); err != nil {
		return media.Result{}, fmt.Errorf("render result: %w", err)
	}
	return result, nil
}

func clientTokenUsage(usage *coremedia.TokenUsage) *media.TokenUsage {
	if usage == nil {
		return nil
	}
	clone := &media.TokenUsage{}
	if usage.InputTokens != nil {
		value := *usage.InputTokens
		clone.InputTokens = &value
	}
	if usage.OutputTokens != nil {
		value := *usage.OutputTokens
		clone.OutputTokens = &value
	}
	if usage.TotalTokens != nil {
		value := *usage.TotalTokens
		clone.TotalTokens = &value
	}
	return clone
}

func toPluginArtifact(artifact jobcontrol.Artifact) (media.Artifact, error) {
	converted := media.Artifact{ArtifactID: artifact.ID, MediaType: artifact.MediaType, Width: artifact.Width, Height: artifact.Height, SizeBytes: artifact.SizeBytes}
	if err := validateClientArtifactMediaType(converted.MediaType); err != nil {
		return media.Artifact{}, err
	}
	if err := converted.Validate(); err != nil {
		return media.Artifact{}, err
	}
	return converted, nil
}

func toPluginArtifactResult(artifact coremedia.ArtifactResult) (media.Artifact, error) {
	converted := media.Artifact{ArtifactID: artifact.ArtifactID, MediaType: artifact.MediaType, Width: artifact.Width, Height: artifact.Height, SizeBytes: artifact.SizeBytes}
	if err := validateClientArtifactMediaType(converted.MediaType); err != nil {
		return media.Artifact{}, err
	}
	if err := converted.Validate(); err != nil {
		return media.Artifact{}, err
	}
	return converted, nil
}

func validateClientArtifactMediaType(value string) error {
	canonical, _, err := mime.ParseMediaType(value)
	if err != nil || !strings.HasPrefix(strings.ToLower(canonical), "image/") {
		return fmt.Errorf("Artifact media type must be an image MIME")
	}
	return nil
}

func problemForJob(source jobcontrol.Job, status string) *plugin.Problem {
	if source.Error != nil {
		code := source.Error.Code
		if validatePluginToken("problem code", code, false) != nil {
			code = "media_execution_failed"
		}
		message := boundedMessage(source.Error.Message)
		if message == "" {
			message = "Media execution failed"
		}
		return &plugin.Problem{Code: code, Message: message, Retryable: source.Error.Retryable}
	}
	if source.Failure != nil {
		code := source.Failure.Code
		if validatePluginToken("problem code", code, false) != nil {
			code = "media_execution_failed"
		}
		message := boundedMessage(source.Failure.Message)
		if message == "" {
			message = "Media execution failed"
		}
		return &plugin.Problem{Code: code, Message: message, Retryable: source.Failure.Retryable}
	}
	if status == "canceled" {
		return &plugin.Problem{Code: "job_canceled", Message: "The durable media Job was canceled"}
	}
	if status == "failed" {
		return &plugin.Problem{Code: "media_execution_failed", Message: "Media execution failed"}
	}
	return &plugin.Problem{Code: "job_pending", Message: "The media Job is still processing", Retryable: true}
}

func validateClientProblemBoundary(problem *plugin.Problem) error {
	if problem == nil {
		return errors.New("render problem is required")
	}
	if err := problem.Validate(); err != nil {
		return err
	}
	if err := validatePluginToken("problem code", problem.Code, false); err != nil {
		return err
	}
	return validatePluginText("problem message", problem.Message, false)
}

func validateClientRenderInput(input plugin.RenderInput) error {
	if err := input.Validate(); err != nil {
		return fmt.Errorf("client render input: %w", err)
	}
	if err := validatePluginToken("render Job ID", input.JobID, false); err != nil {
		return err
	}
	if err := validatePluginToken("render status", input.Status, false); err != nil {
		return err
	}
	if input.Result != nil {
		for index, warning := range input.Result.Warnings {
			if err := validatePluginText(fmt.Sprintf("render warning %d", index), warning, false); err != nil {
				return err
			}
		}
	}
	if input.Problem != nil {
		return validateClientProblemBoundary(input.Problem)
	}
	return nil
}

func (c *Client) bufferClientResponse(ctx context.Context, response plugin.OutboundResponse) (plugin.OutboundResponse, error) {
	if c == nil || c.config.MaxResponseBytes < 1 {
		closeClientResponse(response)
		return plugin.OutboundResponse{}, fmt.Errorf("client max response bytes must be positive")
	}
	defer func() { _ = response.Body.Close() }()
	if err := clientContextErr(ctx); err != nil {
		return plugin.OutboundResponse{}, err
	}
	limit := c.config.MaxResponseBytes
	readLimit := limit
	if limit < int64(^uint64(0)>>1) {
		readLimit++
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, readLimit))
	if err != nil {
		return plugin.OutboundResponse{}, fmt.Errorf("read client response: %w", err)
	}
	if err := clientContextErr(ctx); err != nil {
		return plugin.OutboundResponse{}, err
	}
	if int64(len(body)) > limit {
		return plugin.OutboundResponse{}, fmt.Errorf("%w: %d bytes", ErrClientResponseTooLarge, limit)
	}
	return plugin.OutboundResponse{StatusCode: response.StatusCode, Body: io.NopCloser(bytes.NewReader(body))}, nil
}

func cloneDecodedRequest(source plugin.DecodedRequest) plugin.DecodedRequest {
	clone := source
	clone.Request = source.Request.Clone()
	return clone
}

func cloneRenderInput(source plugin.RenderInput) plugin.RenderInput {
	clone := source
	if source.Result != nil {
		result := source.Result.Clone()
		clone.Result = &result
	}
	if source.Problem != nil {
		problem := *source.Problem
		clone.Problem = &problem
	}
	return clone
}

func cloneClientRawOptions(options map[string]json.RawMessage) map[string]json.RawMessage {
	if options == nil {
		return nil
	}
	clone := make(map[string]json.RawMessage, len(options))
	for key, value := range options {
		clone[key] = append(json.RawMessage(nil), value...)
	}
	return clone
}

func clientPluginError(operation string, err error) error {
	if err == nil {
		return fmt.Errorf("client %s failed", operation)
	}
	return fmt.Errorf("client %s failed: %s", operation, boundedMessage(err.Error()))
}

func contextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func clientContextErr(ctx context.Context) error {
	if ctx == nil {
		return errors.New("nil context")
	}
	return ctx.Err()
}

func closeClientResponse(response plugin.OutboundResponse) {
	if !isNilClientReadCloser(response.Body) {
		_ = response.Body.Close()
	}
}

func isNilClientReadCloser(reader io.ReadCloser) bool {
	if reader == nil {
		return true
	}
	value := reflect.ValueOf(reader)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func isNilClient(delegate plugin.Client) bool {
	if delegate == nil {
		return true
	}
	value := reflect.ValueOf(delegate)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

func isNilClientReader(reader io.Reader) bool {
	if reader == nil {
		return true
	}
	value := reflect.ValueOf(reader)
	switch value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return value.IsNil()
	default:
		return false
	}
}

var _ plugin.Client = (*Client)(nil)
