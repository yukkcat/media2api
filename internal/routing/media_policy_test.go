package routing

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/channelpolicy"
	"github.com/yukkcat/media2api/internal/intake"
	"github.com/yukkcat/media2api/internal/media"
	"github.com/yukkcat/media2api/internal/provider"
)

func TestSimulationFreezesResolvedMediaDefaults(t *testing.T) {
	candidate := routeCandidate(0, 1)
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{candidate},
		credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}},
	}
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.Route == nil {
		t.Fatal("missing selected route")
	}
	policy := result.Route.ProcessingPolicy.Media
	if policy.Delivery != "FORCE_URL" || policy.Storage != "LOCAL" || policy.OutputFormat != "NONE" ||
		policy.ReferenceTransport != "AUTO" || policy.ReferenceFormat != "" || policy.ReferenceConversion != nil ||
		policy.UploadTimeoutSeconds != 30 {
		t.Fatalf("route did not freeze concrete media defaults: %+v", policy)
	}
	if err := result.Validate(); err != nil {
		t.Fatalf("resolved route contradicts evaluation evidence: %v", err)
	}
	if candidate.ProcessingPolicy.Media.Delivery != "" {
		t.Fatal("simulation mutated the configured candidate")
	}
}

func TestSimulationMediaPolicyPrecedence(t *testing.T) {
	no := false
	hours := 0
	defaults := channelpolicy.Media{
		ReferenceConversion: &no, ReferenceFormat: "URL", Delivery: "DEFAULT_URL",
		OutputFormat: "JPEG", Storage: "S3", StorageProfileID: "archive", UploadTimeoutSeconds: 73,
		OutputSaveMode: channelpolicy.SaveManaged, OutputRetentionHours: &hours, ArtifactURLTTLSeconds: 900, OutputFormatMode: "LOCAL", ResponseFormatMode: "LOCAL",
		CountMode: "NATIVE",
	}
	tests := []struct {
		name               string
		systemDelivery     string
		systemResponseMode string
		channel            channelpolicy.Media
		callerDelivery     string
		callerMIME         string
		wantDelivery       string
		wantForced         bool
		wantOutputFormat   string
		wantResponseMode   string
	}{
		{name: "inherit system defaults", wantDelivery: "FORCE_URL", wantOutputFormat: "JPEG"},
		{name: "caller overrides defaults", callerDelivery: "BASE64", callerMIME: "image/png", wantDelivery: "FORCE_BASE64", wantOutputFormat: "PNG"},
		{name: "system force wins over caller", systemDelivery: "FORCE_URL", callerDelivery: "BASE64", wantDelivery: "FORCE_URL", wantForced: true, wantOutputFormat: "JPEG"},
		{name: "caller overrides base64 default", systemDelivery: "DEFAULT_BASE64", callerDelivery: "URL", wantDelivery: "FORCE_URL", wantOutputFormat: "JPEG"},
		{name: "channel request supersedes system force", systemDelivery: "FORCE_URL", channel: channelpolicy.Media{Delivery: "REQUEST"}, callerDelivery: "BASE64", wantDelivery: "FORCE_BASE64", wantOutputFormat: "JPEG"},
		{name: "channel default supersedes system force", systemDelivery: "FORCE_URL", channel: channelpolicy.Media{Delivery: "DEFAULT_BASE64"}, callerDelivery: "URL", wantDelivery: "FORCE_URL", wantOutputFormat: "JPEG"},
		{name: "channel force and encoding win over caller", channel: channelpolicy.Media{Delivery: "FORCE_BASE64", OutputFormat: "WEBP"}, callerDelivery: "URL", callerMIME: "image/png", wantDelivery: "FORCE_BASE64", wantForced: true, wantOutputFormat: "WEBP"},
		{name: "explicit preserve encoding wins over caller", channel: channelpolicy.Media{OutputFormat: "NONE"}, callerMIME: "image/png", wantDelivery: "FORCE_URL", wantOutputFormat: "NONE"},
		{name: "request encoding supersedes system encoding", channel: channelpolicy.Media{OutputFormat: "REQUEST"}, callerMIME: "image/webp", wantDelivery: "FORCE_URL", wantOutputFormat: "WEBP"},
		{name: "request encoding preserves upstream when absent", channel: channelpolicy.Media{OutputFormat: "REQUEST"}, wantDelivery: "FORCE_URL", wantOutputFormat: "NONE"},
		{name: "native response mode ignores local delivery policy", systemDelivery: "FORCE_URL", systemResponseMode: "NATIVE", callerDelivery: "BASE64", wantDelivery: "FORCE_BASE64", wantOutputFormat: "JPEG", wantResponseMode: "NATIVE"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			system := defaults.Clone()
			if test.systemDelivery != "" {
				system.Delivery = test.systemDelivery
			}
			if test.systemResponseMode != "" {
				system.ResponseFormatMode = test.systemResponseMode
			}
			candidate := routeCandidate(0, 1)
			candidate.ProcessingPolicy.Media = test.channel
			repository := &candidateRepositoryStub{
				channels:    []ChannelCandidate{candidate},
				credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}},
			}
			request := simulationRequest()
			request.FallbackDelivery = intake.DeliveryURL
			request.Request.RequestedDelivery = test.callerDelivery
			if err := request.Request.BindImageContract("OPENAI"); err != nil {
				t.Fatal(err)
			}
			if test.callerMIME != "" {
				request.Request.ImageContract.Output.MediaType = &test.callerMIME
			}
			result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{
				MediaDefaults: func(context.Context) (channelpolicy.Media, error) { return system, nil },
			}).Simulate(context.Background(), repository, request)
			if err != nil {
				t.Fatal(err)
			}
			if result.Route == nil {
				t.Fatal("missing selected route")
			}
			want := defaults.Clone()
			want.ReferenceTransport = "AUTO"
			want.ReferenceFormat = ""
			want.ReferenceConversion = nil
			want.Delivery = test.wantDelivery
			want.DeliveryForced = test.wantForced
			want.OutputFormat = test.wantOutputFormat
			if test.wantResponseMode != "" {
				want.ResponseFormatMode = test.wantResponseMode
			}
			if got := result.Route.ProcessingPolicy.Media; !reflect.DeepEqual(got, want) {
				t.Fatalf("frozen media policy = %+v, want %+v", got, want)
			}
		})
	}

	t.Run("missing defaults use protocol fallback", func(t *testing.T) {
		request := simulationRequest()
		request.FallbackDelivery = intake.DeliveryBase64
		got := resolveCandidateMedia(routeCandidate(0, 1), request, channelpolicy.Media{}).ProcessingPolicy.Media
		if got.Delivery != "FORCE_BASE64" || got.OutputFormat != "NONE" || got.Storage != "LOCAL" || got.UploadTimeoutSeconds != 30 {
			t.Fatalf("fallback media policy = %+v", got)
		}
	})
}

func TestSimulationMediaPolicyUsesEffectiveImageRuleEncoding(t *testing.T) {
	candidate := routeCandidate(0, 1)
	candidate.Protocol = "OPENAI"
	candidate.ImageRules = &media.ImageRuleSnapshot{Version: 2, Rules: []media.ImageRule{{
		Action: "set", Path: "output.media_type", Value: json.RawMessage(`"image/jpeg"`),
	}}}
	repository := &candidateRepositoryStub{
		channels:    []ChannelCandidate{candidate},
		credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}},
	}
	request := simulationRequest()
	if err := request.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	callerMIME := "image/png"
	request.Request.ImageContract.Output.MediaType = &callerMIME
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{
		MediaDefaults: func(context.Context) (channelpolicy.Media, error) {
			return channelpolicy.Media{OutputFormatMode: "LOCAL"}, nil
		},
	}).Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if result.Route == nil || result.Route.ProcessingPolicy.Media.OutputFormat != "JPEG" {
		t.Fatalf("image rule encoding was not frozen: %+v", result.Route)
	}
	if *request.Request.ImageContract.Output.MediaType != "image/png" || candidate.ImageRules.ImageRequest != nil {
		t.Fatal("media resolution changed caller intent or configured rules")
	}
}

func TestMediaPolicyFollowsDownstreamSemantics(t *testing.T) {
	defaults := channelpolicy.Media{
		CountMode: "LOCAL", LocalCountLimit: 7, DefaultCount: 2, MaxCount: 20,
		ResponseFormatMode: "LOCAL", Delivery: "DEFAULT_BASE64",
		OutputFormatMode: "LOCAL", OutputFormat: "JPEG",
	}
	channel := channelpolicy.Media{
		CountMode: "LOCAL", ResponseFormatMode: "LOCAL", Delivery: "FORCE_URL",
		OutputFormatMode: "LOCAL", OutputFormat: "WEBP",
	}
	tests := []struct {
		protocol  string
		semantics *media.ImageSemantics
		count     bool
		format    string
		delivery  string
	}{
		{protocol: "MEDIA2API", count: true, format: "WEBP", delivery: "FORCE_URL"},
		{protocol: "OPENAI", count: true, format: "WEBP", delivery: "FORCE_URL"},
		{protocol: "UNIFIED_ASYNC", count: true, format: "NONE", delivery: "FORCE_URL"},
		{protocol: "GEMINI", format: "NONE", delivery: "FORCE_BASE64"},
		{protocol: "CUSTOM_CLIENT", semantics: &media.ImageSemantics{Count: true, Formats: media.FormatPNG}, count: true, format: "NONE", delivery: "FORCE_BASE64"},
		{protocol: "vendor-with-mapped-controls", semantics: &media.ImageSemantics{Count: true, Delivery: true}, count: true, format: "NONE", delivery: "FORCE_URL"},
		{protocol: "vendor-with-fixed-response", semantics: &media.ImageSemantics{Formats: media.RasterFormats}, format: "WEBP", delivery: "FORCE_BASE64"},
	}
	for _, test := range tests {
		t.Run(test.protocol, func(t *testing.T) {
			request := simulationRequest()
			request.DownstreamProtocol = test.protocol
			request.Request.ImageSemantics = test.semantics
			request.Request.RequestedDelivery = "BASE64"
			request.Request.Output.Count = 4
			candidate := routeCandidate(0, 1)
			candidate.ProcessingPolicy.Media = channel
			got := resolveCandidateMedia(candidate, request, defaults).ProcessingPolicy.Media
			if (got.CountMode == "LOCAL") != test.count || (got.LocalImageTotal == 4) != test.count || got.OutputFormat != test.format || got.Delivery != test.delivery {
				t.Fatalf("policy did not respect downstream semantics: %+v", got)
			}
		})
	}
}

func TestImageModeChannelOverrideAndFormatBounds(t *testing.T) {
	request := simulationRequest()
	request.Request.ImageSemantics = &media.ImageSemantics{Count: true, Formats: media.FormatPNG | media.FormatJPEG, Delivery: true}
	request.Request.CountExplicit = true
	request.Request.Output.Count = 3
	if err := request.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	mime := "image/png"
	request.Request.ImageContract.Output.MediaType = &mime
	defaults := channelpolicy.Media{CountMode: "LOCAL", DefaultCount: 2, MaxCount: 20, LocalCountLimit: 7, OutputFormatMode: "LOCAL", OutputFormat: "JPEG", ResponseFormatMode: "LOCAL", Delivery: "FORCE_URL"}
	candidate := routeCandidate(0, 1)
	candidate.ProcessingPolicy.Media = channelpolicy.Media{CountMode: "NATIVE", OutputFormat: "WEBP", ResponseFormatMode: "NATIVE"}
	got := resolveCandidateMedia(candidate, request, defaults).ProcessingPolicy.Media
	if got.CountMode != "NATIVE" || got.LocalImageTotal != 0 || got.ResponseFormatMode != "NATIVE" || got.OutputFormat != "PNG" {
		t.Fatalf("channel mode or legal caller encoding lost: %+v", got)
	}
	candidate.ProcessingPolicy.Media = channelpolicy.Media{CountMode: "LOCAL"}
	request.Request.ImageSemantics.CountDefaulted = true
	got = resolveCandidateMedia(candidate, request, defaults).ProcessingPolicy.Media
	if got.LocalImageTotal != 2 || got.LocalImageIndex != 1 {
		t.Fatalf("native missing-count default replaced local policy: %+v", got)
	}
}

func TestSimulationChecksTheLocalUnitSupplierIntent(t *testing.T) {
	request := simulationRequest()
	request.DownstreamProtocol = "OPENAI"
	request.Request.CountExplicit = true
	request.Request.Output.Count = 4
	if err := request.Request.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	mime := "image/webp"
	request.Request.ImageContract.Output.MediaType = &mime
	candidate := routeCandidate(0, 1)
	candidate.Protocol = "OPENAI"
	repository := &candidateRepositoryStub{channels: []ChannelCandidate{candidate}, credentials: map[string][]CredentialCandidate{candidate.ChannelID: {credentialCandidate(0, 1)}}}
	calls := 0
	planners := provider.CapabilityPlannerResolverFunc(func(s provider.CapabilitySnapshot) (provider.CapabilityPlanner, bool) {
		calls++
		if s.Request.Output.Count != 1 || s.Request.ImageContract.Output.Count.Value == nil || *s.Request.ImageContract.Output.Count.Value != 1 || s.Request.ImageContract.Output.MediaType != nil {
			t.Fatalf("provider capability checked client aggregate instead of a local unit: %+v", s.Request)
		}
		return provider.CapabilityPlannerFunc(func(provider.CapabilitySnapshot) provider.CapabilityDecision { return provider.LosslessCapability() }), true
	})
	module := newRoutingModule(t, planners, ModuleConfig{MediaDefaults: func(context.Context) (channelpolicy.Media, error) {
		return channelpolicy.Media{CountMode: "LOCAL", LocalCountLimit: 10, DefaultCount: 1, MaxCount: 10, OutputFormatMode: "LOCAL", OutputFormat: "REQUEST"}, nil
	}})
	result, err := module.Simulate(context.Background(), repository, request)
	if err != nil {
		t.Fatal(err)
	}
	if calls == 0 || result.Route == nil || result.Route.ProcessingPolicy.Media.LocalImageTotal != 4 || result.Route.ProcessingPolicy.Media.OutputFormat != "WEBP" {
		t.Fatalf("missing frozen aggregate and final encoding: %+v", result)
	}
	if request.Request.Output.Count != 4 || *request.Request.ImageContract.Output.Count.Value != 4 || *request.Request.ImageContract.Output.MediaType != "image/webp" {
		t.Fatal("routing modified the original client intent")
	}
}

func TestSimulationRejectsUnavailableMediaDefaultsBeforeReadingCandidates(t *testing.T) {
	unavailable := errors.New("settings unavailable")
	for _, test := range []struct {
		name     string
		defaults channelpolicy.Media
		err      error
	}{
		{name: "resolver failure", err: unavailable},
		{name: "invalid defaults", defaults: channelpolicy.Media{Storage: "invalid"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			repository := &candidateRepositoryStub{}
			_, err := newRoutingModule(t, losslessResolver(), ModuleConfig{
				MediaDefaults: func(context.Context) (channelpolicy.Media, error) { return test.defaults, test.err },
			}).Simulate(context.Background(), repository, simulationRequest())
			if err == nil || (test.err != nil && !errors.Is(err, test.err)) {
				t.Fatalf("Simulate() error = %v, want preserved defaults failure", err)
			}
			if repository.channelReadLimit != 0 || len(repository.credentialReads) != 0 {
				t.Fatal("read candidates despite invalid media defaults")
			}
		})
	}
}

func TestSimulationResolvesDefaultsOnceAndIsolatesCandidatePolicies(t *testing.T) {
	no, yes := false, true
	hours := 0
	defaults := channelpolicy.Media{ReferenceConversion: &no, OutputRetentionHours: &hours, ArtifactURLTTLSeconds: 900}
	first, second := routeCandidate(1, 1), routeCandidate(0, 1)
	first.ProcessingPolicy.Media.ReferenceConversion = &yes
	repository := &candidateRepositoryStub{channels: []ChannelCandidate{first, second}}
	reads := 0
	result, err := newRoutingModule(t, losslessResolver(), ModuleConfig{
		MediaDefaults: func(context.Context) (channelpolicy.Media, error) {
			reads++
			return defaults, nil
		},
	}).Simulate(context.Background(), repository, simulationRequest())
	if err != nil {
		t.Fatal(err)
	}
	if reads != 1 || len(result.Evaluations) != 2 {
		t.Fatalf("defaults reads = %d, evaluations = %d; want 1 and 2", reads, len(result.Evaluations))
	}
	for i := range result.Evaluations {
		policy := result.Evaluations[i].Candidate.ProcessingPolicy.Media
		if policy.ReferenceTransport != "AUTO" || policy.ReferenceConversion != nil || policy.OutputRetentionHours == defaults.OutputRetentionHours {
			t.Fatal("frozen media policy aliases configuration pointers")
		}
	}
	left, right := result.Evaluations[0].Candidate.ProcessingPolicy.Media, result.Evaluations[1].Candidate.ProcessingPolicy.Media
	if left.OutputRetentionHours == right.OutputRetentionHours {
		t.Fatal("candidate policies share mutable retention hours")
	}
	*left.OutputRetentionHours = 24
	if *right.OutputRetentionHours != 0 || *defaults.OutputRetentionHours != 0 {
		t.Fatal("changing one frozen policy changed another candidate or defaults")
	}
}
