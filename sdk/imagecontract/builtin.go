package imagecontract

import (
	"encoding/json"
	"sync"
)

// BuiltinValidator is the immutable registry shared by the host and the public
// SDK. A new namespace still needs an explicit consumer; schema registration
// alone never makes an extension executable.
var builtinValidator = sync.OnceValue(func() *Validator {
	var definitions []ExtensionDefinition
	for _, name := range []string{"media2api.openai.options", "media2api.gemini.options", "media2api.gemini.part", "media2api.qwen-images.options", "media2api.qwen-native-images.options", "media2api.qwen-native-images.result", "media2api.seedream-images.options", "media2api.grok-images.options", "media2api.qwen-images.result", "media2api.seedream-images.result", "media2api.grok-images.result", "media2api.wan-images.options", "media2api.wan-images.result", "media2api.imagen-images.options", "media2api.imagen-images.result", "media2api.ideogram-v4-images.options", "media2api.ideogram-v4-images.result", "media2api.jimeng-images.options", "media2api.jimeng-images.result"} {
		definitions = append(definitions, ExtensionDefinition{Namespace: name, Version: "1.0.0", Schema: json.RawMessage(`{"type":"object"}`)})
	}
	for _, vendor := range []string{"flux", "stability", "hunyuan", "zhipu", "minimax", "recraft", "firefly"} {
		for _, suffix := range []string{"options", "result"} {
			definitions = append(definitions, ExtensionDefinition{Namespace: "media2api." + vendor + "-images." + suffix, Version: "1.0.0", Schema: json.RawMessage(`{"type":"object"}`)})
		}
	}
	v, err := NewValidator(definitions)
	if err != nil {
		panic(err)
	}
	return v
})

func BuiltinValidator() *Validator { return builtinValidator() }

func (r Request) Clone() Request {
	data, _ := json.Marshal(r)
	var clone Request
	_ = json.Unmarshal(data, &clone)
	return clone
}

func (r Result) Clone() Result {
	data, _ := json.Marshal(r)
	var clone Result
	_ = json.Unmarshal(data, &clone)
	return clone
}
