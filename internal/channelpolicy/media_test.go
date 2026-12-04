package channelpolicy

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/yukkcat/media2api/internal/media"
)

func TestResolveMediaFreezesReferenceTransportForNewAttempts(t *testing.T) {
	on, off := true, false
	for _, tc := range []struct {
		name              string
		defaults, channel Media
	}{
		{name: "new channel"},
		{name: "legacy disabled channel", channel: Media{ReferenceConversion: &off, ReferenceFormat: "URL"}},
		{name: "legacy URL channel", channel: Media{ReferenceConversion: &on, ReferenceFormat: "URL"}},
		{name: "legacy byte channel", channel: Media{ReferenceConversion: &on, ReferenceFormat: "BASE64"}},
		{name: "legacy inherited format", defaults: Media{ReferenceFormat: "URL"}, channel: Media{ReferenceConversion: &on, ReferenceFormat: "INHERIT"}},
		{name: "channel AUTO with legacy fields", channel: Media{ReferenceTransport: "AUTO", ReferenceConversion: &on, ReferenceFormat: "URL"}},
		{name: "channel URL override", channel: Media{ReferenceTransport: "URL"}},
		{name: "channel bytes override", channel: Media{ReferenceTransport: "BASE64", ReferenceConversion: &on, ReferenceFormat: "URL"}},
		{name: "system URL override", defaults: Media{ReferenceTransport: "URL"}},
		{name: "system bytes override", defaults: Media{ReferenceTransport: "BASE64"}},
		{name: "conflicting system and channel overrides", defaults: Media{ReferenceTransport: "URL", ReferenceConversion: &on, ReferenceFormat: "URL"}, channel: Media{ReferenceTransport: "BASE64", ReferenceConversion: &on, ReferenceFormat: "BASE64"}},
		{name: "legacy system URL override", defaults: Media{ReferenceConversion: &on, ReferenceFormat: "URL"}},
		{name: "legacy system bytes override", defaults: Media{ReferenceConversion: &on, ReferenceFormat: "BASE64"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			beforeDefault, beforeChannel := tc.defaults.Clone(), tc.channel.Clone()
			got := ResolveMedia(tc.defaults, tc.channel, "", "URL", "")
			if got.ReferenceTransport != "AUTO" || got.ReferenceConversion != nil || got.ReferenceFormat != "" {
				t.Fatalf("new Attempt retained a manual reference override: %+v", got)
			}
			if err := got.Validate(); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(tc.defaults, beforeDefault) || !reflect.DeepEqual(tc.channel, beforeChannel) {
				t.Fatal("new Attempt resolution mutated configured defaults or channel")
			}
		})
	}
}

func TestHistoricalMediaSnapshotPreservesTransport(t *testing.T) {
	for _, raw := range []string{
		`{"reference_conversion":false,"reference_format":"BASE64"}`,
		`{"reference_conversion":true,"reference_format":"URL"}`,
		`{"reference_transport":"URL"}`,
		`{"reference_transport":"BASE64"}`,
	} {
		var policy Media
		if err := json.Unmarshal([]byte(raw), &policy); err != nil {
			t.Fatal(err)
		}
		if err := policy.Validate(); err != nil {
			t.Fatal(err)
		}
		if got := policy.Clone(); !reflect.DeepEqual(got, policy) {
			t.Fatalf("historical policy changed during snapshot hydration: got %+v, want %+v", got, policy)
		}
	}
	if err := (Media{ReferenceTransport: "INHERIT"}).Validate(); err == nil {
		t.Fatal("accepted unsupported reference transport")
	}
}

func TestMissingSaveModeUsesOnDemandAndRequestedStore(t *testing.T) {
	for _, delivery := range []string{"URL", "BASE64"} {
		defaults := Media{Storage: "S3", StorageProfileID: "archive", ArtifactURLTTLSeconds: 600}
		frozen := ResolveMedia(defaults, Media{OutputSaveMode: "INHERIT"}, delivery, "URL", "")
		if err := frozen.ValidateResolved(); err != nil {
			t.Fatal(err)
		}
		if frozen.OutputSaveMode != SaveOnDemand || frozen.OutputRetentionHours == nil || *frozen.OutputRetentionHours != 0 ||
			frozen.OutputStorage() != "S3" ||
			frozen.StorageProfileID != "archive" || frozen.ArtifactURLTTLSeconds != 600 || frozen.Delivery != "FORCE_"+delivery {
			t.Fatalf("unexpected default for %s: %+v", delivery, frozen)
		}
	}
}

func TestMediaRetentionSnapshotRequiresResolvedPolicy(t *testing.T) {
	for _, ttl := range []int{0, -1, 604801} {
		policy := ResolveMedia(Media{}, Media{}, "URL", "URL", "")
		policy.ArtifactURLTTLSeconds = ttl
		if err := policy.ValidateResolved(); err == nil {
			t.Fatalf("accepted invalid frozen retention TTL %d", ttl)
		}
	}
	var unresolved Media
	if err := json.Unmarshal([]byte(`{"storage":"S3","storage_profile_id":"archive","retain_outputs":true,"background_archive":true,"delivery":"FORCE_BASE64","output_format":"NONE","upload_timeout_seconds":30,"artifact_url_ttl_seconds":900}`), &unresolved); err != nil {
		t.Fatal(err)
	}
	if err := unresolved.ValidateResolved(); err == nil {
		t.Fatal("accepted an Attempt policy without frozen retention fields")
	}
	if unresolved.OutputStorage() != "" {
		t.Fatalf("unresolved policy selected a storage target: %+v", unresolved)
	}
}

func TestResolvedMediaRequiresExplicitStorageIdentity(t *testing.T) {
	base := ResolveMedia(Media{Storage: "S3", StorageProfileID: "archive"}, Media{}, "URL", "URL", "")
	for _, test := range []struct {
		name, storage, profileID string
		valid                    bool
	}{
		{name: "cloud profile", storage: "S3", profileID: "archive", valid: true},
		{name: "cloud profile missing", storage: "S3"},
		{name: "cloud profile whitespace", storage: "S3", profileID: " "},
		{name: "cloud profile invalid", storage: "S3", profileID: "profile:archive"},
		{name: "local storage", storage: "LOCAL", valid: true},
		{name: "local with cloud profile", storage: "LOCAL", profileID: "archive"},
	} {
		t.Run(test.name, func(t *testing.T) {
			policy := base.Clone()
			policy.Storage, policy.StorageProfileID = test.storage, test.profileID
			if err := policy.ValidateResolved(); (err == nil) != test.valid {
				t.Fatalf("ValidateResolved() error = %v, want valid=%t", err, test.valid)
			}
		})
	}
}

func TestInheritedManagedStorageDoesNotDependOnDelivery(t *testing.T) {
	for _, delivery := range []string{"URL", "BASE64"} {
		for _, storage := range []string{"LOCAL", "S3"} {
			defaults := Media{OutputSaveMode: SaveManaged, Storage: "S3", StorageProfileID: "archive"}
			channel := Media{OutputSaveMode: "INHERIT", Storage: storage}
			frozen := ResolveMedia(defaults, channel, delivery, "URL", "")
			if err := frozen.ValidateResolved(); err != nil {
				t.Fatal(err)
			}
			if frozen.OutputStorage() != storage || frozen.OutputSaveMode != SaveManaged || frozen.Delivery != "FORCE_"+delivery {
				t.Fatalf("%s %s: %+v", delivery, storage, frozen)
			}
		}
	}
}

// The system lifetime, destination and channel save mode resolve independently.
func TestSaveModeFreezesDestinationAndLifetime(t *testing.T) {
	hours, zero := 24, 0
	defaults := Media{Storage: "LOCAL", OutputSaveMode: SaveManaged, OutputRetentionHours: &hours}
	channel := Media{Storage: "S3", StorageProfileID: "archive", OutputSaveMode: SaveOnDemand}
	frozen := ResolveMedia(defaults, channel, "URL", "URL", "")
	if err := frozen.ValidateResolved(); err != nil {
		t.Fatal(err)
	}
	if frozen.OutputSaveMode != SaveOnDemand || frozen.OutputStorage() != "S3" || frozen.StorageProfileID != "archive" || *frozen.OutputRetentionHours != 24 {
		t.Fatalf("unexpected on-demand cloud policy: %+v", frozen)
	}
	channel.OutputSaveMode = SaveManaged
	channel.OutputRetentionHours = &zero
	managed := ResolveMedia(defaults, channel, "BASE64", "URL", "")
	if err := managed.ValidateResolved(); err != nil {
		t.Fatal(err)
	}
	hours, zero = 3, 4
	if *managed.OutputRetentionHours != 0 || managed.OutputSaveMode != SaveManaged || *frozen.OutputRetentionHours != 24 {
		t.Fatalf("snapshot lost explicit zero or retained a mutable pointer: %+v", managed)
	}
}

func TestSupplierImageRequestLocalOutputFormatStripsUpstreamEncodingAndCompression(t *testing.T) {
	req := media.Request{
		Kind:          media.KindImage,
		Operation:     media.OperationGenerate,
		PublicModelID: "gpt-image-2",
		Prompt:        "a paper crane",
		Output:        media.OutputOptions{Count: 1},
		ProviderOptions: map[string]json.RawMessage{
			"output_format":      json.RawMessage(`"webp"`),
			"output_compression": json.RawMessage(`80`),
			"moderation":         json.RawMessage(`"low"`),
		},
	}
	if err := req.BindImageContract("OPENAI"); err != nil {
		t.Fatal(err)
	}
	got := SupplierImageRequest(req, Media{OutputFormatMode: "LOCAL"})
	if got.ImageContract == nil || got.ImageContract.Output.MediaType != nil {
		t.Fatalf("expected MediaType cleared, got %+v", got.ImageContract)
	}
	projected, err := got.ProjectImageProtocol("OPENAI", "gpt-image-2")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := projected.ProviderOptions["output_format"]; exists {
		t.Fatalf("output_format leaked to upstream: %+v", projected.ProviderOptions)
	}
	if _, exists := projected.ProviderOptions["output_compression"]; exists {
		t.Fatalf("output_compression leaked without output_format: %+v", projected.ProviderOptions)
	}
	if string(projected.ProviderOptions["moderation"]) != `"low"` {
		t.Fatalf("unrelated option lost: %+v", projected.ProviderOptions)
	}
}
