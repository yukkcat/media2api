package app

import (
	"testing"

	"github.com/yukkcat/media2api/internal/controlplane"
	providerbuiltin "github.com/yukkcat/media2api/internal/provider/builtin"
	"github.com/yukkcat/media2api/internal/provider/gemini"
	"github.com/yukkcat/media2api/internal/provider/openai"
	providerasync "github.com/yukkcat/media2api/internal/provider/unifiedasync"
	publicplugin "github.com/yukkcat/media2api/sdk/plugin"
)

func TestBuiltinPluginFamiliesSpanDirectionsWithoutChangingExactRevisions(t *testing.T) {
	application := New(Config{}, nil, "family-test")
	catalog, err := application.buildPluginCatalog()
	if err != nil {
		t.Fatal(err)
	}
	page, err := catalog.ListPlugins(t.Context(), controlplane.PluginCatalogRequest{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[publicplugin.PluginKey]publicplugin.ProtocolFamily{
		{Kind: "client", ID: "unified-async", Version: providerbuiltin.UnifiedAsyncPluginVersion}:   {ID: "media2api/unified-async", Name: "M2A Async Jobs", Category: "platform", Author: "Media2API"},
		{Kind: "provider", ID: "unified-async", Version: providerbuiltin.UnifiedAsyncPluginVersion}: {ID: "media2api/unified-async", Name: "M2A Async Jobs", Category: "platform", Author: "Media2API"},
		{Kind: "client", ID: "openai-images", Version: "1.0.0"}:                                     {ID: "media2api/openai-images", Name: "OpenAI Images", Category: "official", Author: "Media2API"},
		{Kind: "provider", ID: "openai-images", Version: "1.0.0"}:                                   {ID: "media2api/openai-images", Name: "OpenAI Images", Category: "official", Author: "Media2API"},
		{Kind: "client", ID: "gemini-images", Version: providerbuiltin.GeminiPluginVersion}:         {ID: "media2api/gemini-images", Name: "Gemini Images", Category: "official", Author: "Media2API"},
		{Kind: "provider", ID: "gemini-images", Version: providerbuiltin.GeminiPluginVersion}:       {ID: "media2api/gemini-images", Name: "Gemini Images", Category: "official", Author: "Media2API"},
		{Kind: "client", ID: "platform-images", Version: "1.0.0"}:                                   {ID: "media2api/platform-images", Name: "M2A OpenAI Images", Category: "platform", Author: "Media2API"},
		{Kind: "provider", ID: "media2api-images", Version: "1.0.0"}:                                {ID: "media2api/platform-images", Name: "M2A OpenAI Images", Category: "platform", Author: "Media2API"},
		{Kind: "provider", ID: "qwen-images", Version: "1.0.0"}:                                     {ID: "media2api/qwen-images", Name: "千问 · OpenAI 兼容", Category: "official", Author: "Media2API"},
		{Kind: "provider", ID: "seedream-images", Version: "1.0.0"}:                                 {ID: "media2api/seedream-images", Name: "火山方舟 · 豆包 Seedream", Category: "official", Author: "Media2API"},
		{Kind: "provider", ID: "grok-images", Version: "1.0.0"}:                                     {ID: "media2api/grok-images", Name: "Grok Images", Category: "official", Author: "Media2API"},
	}
	for id, name := range map[string]string{"qwen-native-images": "千问 · DashScope 原生", "wan-images": "万相 · DashScope", "imagen-images": "Google Imagen", "ideogram-v4-images": "Ideogram 4.0", "jimeng-images": "即梦 API", "flux-images": "FLUX · BFL", "stability-images": "Stability AI", "hunyuan-images": "腾讯混元", "zhipu-images": "智谱 Images", "minimax-images": "MiniMax Images", "recraft-images": "Recraft", "firefly-images": "Adobe Firefly"} {
		for _, kind := range []publicplugin.PluginKind{"client", "provider"} {
			want[publicplugin.PluginKey{Kind: kind, ID: id, Version: "1.0.0"}] = publicplugin.ProtocolFamily{ID: "media2api/" + id, Name: name, Category: "official", Author: "Media2API"}
		}
	}
	for _, id := range []string{"qwen-images", "seedream-images", "grok-images"} {
		want[publicplugin.PluginKey{Kind: "client", ID: id, Version: "1.0.0"}] = want[publicplugin.PluginKey{Kind: "provider", ID: id, Version: "1.0.0"}]
	}

	if len(page.Data) != len(want) {
		t.Fatalf("got %d entries, want %d (test providers must remain excluded)", len(page.Data), len(want))
	}
	for _, descriptor := range page.Data {
		family, found := want[descriptor.Manifest.Key]
		origin, adapter := "builtin", ""
		switch descriptor.Manifest.Key.ID {
		case "openai-images":
			adapter = openai.AdapterRevision
		case "gemini-images":
			adapter = gemini.AdapterRevision
		case "media2api-images":
			adapter = openai.Media2APIAdapterRevision
		case "unified-async":
			adapter = providerasync.AdapterRevision
		case "qwen-images", "qwen-native-images", "seedream-images", "grok-images", "wan-images", "imagen-images", "ideogram-v4-images", "jimeng-images", "flux-images", "stability-images", "hunyuan-images", "zhipu-images", "minimax-images", "recraft-images", "firefly-images":
			origin, adapter = "trusted", "plugin/"+descriptor.Manifest.Key.ID+"/"+descriptor.Manifest.Key.Version
		}
		if !found || descriptor.Origin != origin || descriptor.Manifest.ProtocolFamily == nil || *descriptor.Manifest.ProtocolFamily != family {
			t.Fatalf("unexpected builtin family declaration: %+v", descriptor)
		}
		delete(want, descriptor.Manifest.Key)
		if descriptor.Manifest.Key.Kind == publicplugin.PluginKindProvider {
			if descriptor.ProviderBinding == nil || descriptor.ProviderBinding.AdapterRevision != adapter {
				t.Fatalf("family metadata changed exact provider binding: %+v", descriptor)
			}
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing exact registrations: %+v", want)
	}
}
