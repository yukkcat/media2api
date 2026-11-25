package jsonimage

import publicplugin "github.com/yukkcat/media2api/sdk/plugin"

// The same interface description accompanies both registrations of a protocol.
// It describes the implemented wire format, not a vendor-wide capability claim.
func (v Vendor) interfaceDocumentation() []publicplugin.DocField {
	var format, scope string
	switch v {
	case Recraft:
		format, scope = "Recraft V4.1 JSON", "同步生图、图生图、风格参考（栅格图片）"
	case Firefly:
		format, scope = "Firefly Image5 v4 JSON", "生图、参考图编辑、图片上传及任务查询"
	case Flux:
		format, scope = "BFL FLUX.2 任务 JSON", "生图、参考图编辑、提交与查询"
	case Stability:
		format, scope = "Stable Image v2beta multipart", "生图、图生图、编辑、放大及异步查询"
	case Hunyuan:
		format, scope = "腾讯云混元任务 JSON", "生图、单图参考、签名提交与查询"
	case Zhipu:
		format, scope = "智谱 Images JSON", "同步与异步文生图"
	case MiniMax:
		format, scope = "MiniMax image_generation JSON", "文生图、人物参考图"
	case Qwen:
		format, scope = "OpenAI 兼容 Images JSON（千问扩展）", "同步生图、参考图编辑"
	case QwenNative:
		format, scope = "DashScope 多模态 JSON", "生图、参考图编辑、同步及异步任务"
	case Seedream:
		format, scope = "方舟 Images JSON", "同步生图、参考图编辑"
	case Grok:
		format, scope = "xAI Images JSON", "同步生图、参考图编辑"
	case Wan:
		format, scope = "DashScope 多模态 JSON", "生图、参考图编辑、同步及异步任务"
	case Imagen:
		format, scope = "Vertex AI predict JSON", "文本生图"
	case Ideogram:
		format, scope = "Ideogram V4 multipart", "生图、单图 Remix"
	case Jimeng:
		format, scope = "即梦视觉服务任务 JSON", "生图、参考图编辑、提交与查询"
	default:
		return nil
	}
	return []publicplugin.DocField{{Name: "接口格式", Value: format}, {Name: "已接入", Value: scope}}
}
