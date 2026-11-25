import { isLosslessNumber, parse } from 'lossless-json'
import { buildSubmission } from '@/shared/domain/image-submission'
import { formatJSON } from '@/shared/domain/json-format'
import type { ProtocolDocumentation } from '@/shared/domain/plugin-documentation-types'
import type { components } from '@/shared/api/generated'
import { imageProtocolLabels, type ImageProtocol } from '@/shared/image-protocols'
import { protocolDisplayName } from '@/shared/domain/protocol-display'
import clientExample from '../../../../docs/examples/image-ir-client.json'
import providerExample from '../../../../docs/examples/image-ir-provider.json'
import editClientExample from '../../../../docs/examples/image-ir-edit-client.json'
import editProviderExample from '../../../../docs/examples/image-ir-edit-provider.json'
import samples from '../../../../internal/protocol/previewassets/fixtures.json'
import responseExamples from '../../../../internal/protocol/imagepreview/response-preview-fixtures.json'

type Input = components['schemas']['ImageConversionPreviewInput']
export type ImageConversionPreviewResult = components['schemas']['ImageConversionPreviewOutput']
export type PreviewProtocol = Input['client_protocol']
export type PreviewOperation = 'generate' | 'edit'
export type PreviewDirection = 'request' | 'response'
export const previewProtocols: { value: PreviewProtocol; label: string }[] = [
  ...Object.entries(imageProtocolLabels).map(([value, label]) => ({ value: value as ImageProtocol, label })),
  { value: 'CUSTOM', label: protocolDisplayName('CUSTOM') },
]
export const previewModels: Partial<Record<PreviewProtocol, string>> = {
  MEDIA2API: 'image-demo', OPENAI: 'gpt-image-1', GEMINI: 'gemini-2.5-flash-image',
  QWEN_IMAGES: 'qwen-image-3.0-pro', QWEN_NATIVE_IMAGES: 'qwen-image-3.0-pro',
  SEEDREAM_IMAGES: 'doubao-seedream-4-5-251128', GROK_IMAGES: 'grok-imagine-image',
  WAN_IMAGES: 'wan2.6-t2i', IMAGEN_IMAGES: 'imagen-4.0-generate-001',
  IDEOGRAM_V4_IMAGES: 'ideogram-v4', JIMENG_IMAGES: 't2i_v40_jimeng',
  FLUX_IMAGES: 'flux-2-pro', STABILITY_IMAGES: 'core', HUNYUAN_IMAGES: 'hunyuan-image',
  ZHIPU_IMAGES: 'glm-image', MINIMAX_IMAGES: 'image-01', RECRAFT_IMAGES: 'recraftv4_1',
  FIREFLY_IMAGES: 'firefly_image', CUSTOM: 'custom-image',
}
export const stabilityOperations = [
  'generate/core', 'generate/ultra', 'generate/sd3', 'edit/inpaint', 'edit/erase', 'edit/outpaint',
  'edit/search-and-replace', 'edit/search-and-recolor', 'edit/remove-background',
  'edit/replace-background-and-relight', 'upscale/fast', 'upscale/conservative', 'upscale/creative',
  'control/sketch', 'control/structure', 'control/style', 'control/style-transfer',
] as const
export type StabilityOperation = typeof stabilityOperations[number]
export const previewStages = { input: '输入检查', decode: '下游请求解析', rules: '参数规则', encode: '上游请求编码', response_decode: '上游响应解析', response_encode: '下游响应编码' }
export const previewJSON = formatJSON

const modelExamples: Partial<Record<PreviewProtocol, string>> = previewModels
export function previewModel(protocol: PreviewProtocol, operation: PreviewOperation) {
  if (protocol === 'STABILITY_IMAGES' && operation === 'edit') return 'ultra'
  if (protocol === 'WAN_IMAGES' && operation === 'edit') return 'wan2.6-image'
  return modelExamples[protocol] ?? 'custom-image'
}

export function requestModelHint(protocol: PreviewProtocol) {
  if (protocol === 'CUSTOM') return '与请求映射模板解析出的模型名保持一致。'
  if (protocol === 'JIMENG_IMAGES') return '与请求 JSON 中的 req_key 保持一致。'
  if (protocol === 'FIREFLY_IMAGES') return '与请求 JSON 中的 modelId 保持一致。'
  if (protocol === 'STABILITY_IMAGES') return 'Stability 模型由接口操作路径指定；此处填写用于中间态的公共模型名。'
  if (['GEMINI', 'IMAGEN_IMAGES', 'IDEOGRAM_V4_IMAGES', 'FLUX_IMAGES', 'HUNYUAN_IMAGES'].includes(protocol)) return '调用时从接口路径读取，此处填写用于预览的模型名。'
  return '与请求 JSON 中的 model 保持一致。'
}

function stabilityRequest(operation: StabilityOperation) {
  const refs = samples.map(sample => `data:${sample.media_type};base64,${sample.base64}`)
  const body: Record<string, unknown> = { output_format: 'png' }
  if (!['edit/erase', 'edit/remove-background', 'upscale/fast', 'edit/replace-background-and-relight'].includes(operation)) body.prompt = '将原图转换为水彩插画'
  if (operation !== 'generate/core') body.image = refs[0]
  if (['edit/inpaint', 'edit/erase'].includes(operation)) body.mask = refs[1]
  if (operation === 'generate/sd3') Object.assign(body, { model: 'sd3.5-large', mode: 'image-to-image', strength: 0.7 })
  if (operation === 'generate/ultra') body.strength = 0.7
  if (operation === 'edit/outpaint') body.left = 256
  if (operation === 'edit/search-and-replace') body.search_prompt = '杯子'
  if (operation === 'edit/search-and-recolor') body.select_prompt = '杯子'
  if (operation === 'edit/replace-background-and-relight') { delete body.image; Object.assign(body, { subject_image: refs[0], background_reference: refs[1], background_prompt: '阳光下的花园' }) }
  if (operation === 'control/style-transfer') { delete body.image; Object.assign(body, { init_image: refs[0], style_image: refs[1] }) }
  return previewJSON(body)
}

export function previewRequest(protocol: PreviewProtocol, operation: PreviewOperation, model: string, stabilityOperation: StabilityOperation = operation === 'edit' ? 'edit/inpaint' : 'generate/core', documentation?: ProtocolDocumentation, fields: Record<string, string> = {}) {
  const edit = operation === 'edit'
  if (!edit && protocol !== 'CUSTOM' && (protocol !== 'STABILITY_IMAGES' || stabilityOperation === 'generate/core')) {
    if (!documentation) throw new Error('请等待协议资料加载，或手动填写请求 JSON。')
    const { body } = buildSubmission(protocol, { model, prompt: '画一只橘猫', negativePrompt: '', count: 1, delivery: 'url', protocolFields: fields, protocolContext: { documentation } })
    return previewJSON(body.kind === 'multipart' ? body.fields : body)
  }
  const prompt = edit ? '将两张参考图合成一张水彩插画' : '画一只橘猫'
  if (protocol === 'GEMINI') return previewJSON({ contents: [{ role: 'user', parts: [{ text: prompt }, ...(edit ? samples.map(sample => ({ inlineData: { mimeType: sample.media_type, data: sample.base64 } })) : [])] }], generationConfig: { responseModalities: ['IMAGE'] } })
  if (protocol === 'CUSTOM') return previewJSON({ model, description: prompt, amount: 1, ...(edit ? { images: samples.map(sample => ({ artifact_id: sample.artifact_id, media_type: sample.media_type, role: 'source' })) } : {}) })
  const imageURLs = samples.map(sample => `data:${sample.media_type};base64,${sample.base64}`)
  if (protocol === 'STABILITY_IMAGES') return stabilityRequest(stabilityOperation)
  if (protocol === 'FLUX_IMAGES') return previewJSON({ prompt: edit ? '将参考图改成插画' : prompt, width: 1536, height: 1024, ...(edit ? { input_image: imageURLs[0], input_image_2: imageURLs[1] } : {}) })
  if (protocol === 'HUNYUAN_IMAGES') return previewJSON({ Prompt: edit ? '将参考图改成插画' : prompt, Resolution: '1024:1024', Num: 1, Revise: 0, ...(edit ? { ContentImage: { Base64: samples[0].base64 } } : {}) })
  if (protocol === 'ZHIPU_IMAGES') return previewJSON({ model, prompt, size: '1280x1280', quality: 'hd', watermark_enabled: true })
  if (protocol === 'RECRAFT_IMAGES') return previewJSON({ model, prompt, n: 1, random_seed: 42, image_format: 'png', ...(edit ? { image_url: imageURLs[0], strength: 0.5 } : { size: '1536x1024' }) })
  if (protocol === 'FIREFLY_IMAGES') return previewJSON({ modelId: model, prompt, numVariations: 1, resolutionLevel: '2.4MP', seeds: [42], ...(edit ? { referenceBlobs: [{ source: { url: imageURLs[0] }, usage: 'general' }] } : { aspectRatio: '4:3' }) })
  if (protocol === 'MINIMAX_IMAGES') return previewJSON({ model, prompt, aspect_ratio: '3:2', n: 1, prompt_optimizer: false, ...(edit ? { subject_reference: [{ type: 'character', image_file: imageURLs[0] }] } : {}) })
  if (protocol === 'QWEN_IMAGES' || protocol === 'SEEDREAM_IMAGES') return previewJSON({ model, prompt, size: '1536x1024', ...(protocol === 'QWEN_IMAGES' ? { n: 1, negative_prompt: '模糊' } : { watermark: false }), ...(edit ? { image: imageURLs } : {}) })
  if (protocol === 'JIMENG_IMAGES') return previewJSON({ req_key: model, prompt, width: 1536, height: 1024, force_single: true, ...(edit ? { image_urls: imageURLs } : {}) })
  if (protocol === 'WAN_IMAGES' || protocol === 'QWEN_NATIVE_IMAGES') return previewJSON({ model, input: { messages: [{ role: 'user', content: [{ text: prompt }, ...(edit ? imageURLs.map(image => ({ image })) : [])] }] }, parameters: { n: 1, size: '1536*1024', watermark: false } })
  if (protocol === 'IMAGEN_IMAGES') return previewJSON({ instances: [{ prompt }], parameters: { sampleCount: 1, aspectRatio: '3:2', sampleImageSize: '1K' } })
  if (protocol === 'IDEOGRAM_V4_IMAGES') return previewJSON({ text_prompt: prompt, resolution: '1536x1024', ...(edit ? { image: imageURLs[0] } : {}) })
  if (protocol === 'GROK_IMAGES') return previewJSON({ model, prompt, n: 1, aspect_ratio: '3:2', resolution: '1k', ...(edit ? { images: imageURLs.map(url => ({ url })) } : {}) })
  return previewJSON({ model, prompt, n: 1, ...(edit ? { images: samples.map(sample => ({ image_url: `data:${sample.media_type};base64,${sample.base64}` })) } : {}) })
}

export function previewResponse(protocol: PreviewProtocol) {
  return previewJSON(responseExamples[protocol])
}

export function previewNotes(client: PreviewProtocol, provider: PreviewProtocol, operation: PreviewOperation) {
  const notes: string[] = []
  if (operation === 'edit') {
    notes.push(client === 'CUSTOM' ? '参考图使用内置模拟素材 preview-image-1 和 preview-image-2，不读取外部图片。' : '使用内置 PNG 模拟参考图，不读取外部图片。')
    if (['IMAGEN_IMAGES', 'ZHIPU_IMAGES'].includes(provider)) notes.push('目标协议当前只转换文本生图，参考图会省略并列出。')
    if (['IDEOGRAM_V4_IMAGES', 'HUNYUAN_IMAGES', 'RECRAFT_IMAGES'].includes(provider)) notes.push('目标请求只使用第一张参考图，其余图片会省略并列出。')
    if (provider === 'MINIMAX_IMAGES') notes.push('目标请求将参考图作为人物参考。')
    if (provider === 'JIMENG_IMAGES') notes.push('目标 image_urls 显示占位地址，实际调用使用平台素材的临时地址。')
  }
  if (client === 'IDEOGRAM_V4_IMAGES' || (client === 'OPENAI' && operation === 'edit')) notes.push('这里用 JSON 展示输入，实际请求会编码为 multipart。')
  if (client === 'STABILITY_IMAGES' || provider === 'STABILITY_IMAGES') notes.push('Stability 通过独立操作路径确定接口；放大操作只支持目标为 Stability 的预览。')
  return notes
}

export function previewTemplate(direction: 'client' | 'provider', operation: PreviewOperation) {
  return previewJSON(direction === 'client' ? operation === 'edit' ? editClientExample : clientExample : operation === 'edit' ? editProviderExample : providerExample)
}

export function parsePreviewDocument(text: string, label: string): Record<string, unknown> {
  if (new TextEncoder().encode(text).length > 65536) throw new Error(`${label}不能超过 64 KiB。`)
  let value: unknown
  try { value = parse(text) } catch { throw new Error(`${label}不是有效的 JSON，请检查括号、引号和逗号。`) }
  if (!isDocument(value)) throw new Error(`${label}必须是 JSON 对象。`)
  return value
}

function isDocument(value: unknown): value is Record<string, unknown> { return value !== null && typeof value === 'object' && !Array.isArray(value) && !isLosslessNumber(value) }

/** Validate each direction separately and retain the intermediate value when target encoding fails. */
export function readImageConversionPreview(value: unknown, direction: PreviewDirection = 'request'): ImageConversionPreviewResult {
  const bad = () => { throw new Error('转换预览返回了无法识别的结果，请检查管理服务版本。') }
  if (!isDocument(value) || typeof value.compatible !== 'boolean' || typeof value.codec_revision !== 'string' || !value.codec_revision) return bad()
  for (const key of ['image_request', 'provider_request', 'original_image_request', 'image_result', 'client_response']) { if (value[key] !== undefined && !isDocument(value[key])) return bad() }
  if (value.simulated_assets !== undefined && typeof value.simulated_assets !== 'boolean') return bad()
  if (value.omitted_fields !== undefined && (!Array.isArray(value.omitted_fields) || value.omitted_fields.some(item => !isDocument(item) || typeof item.path !== 'string' || typeof item.reason !== 'string'))) return bad()
  if (value.rule_changes !== undefined && (!Array.isArray(value.rule_changes) || value.rule_changes.some(item => !isDocument(item) || typeof item.path !== 'string' || typeof item.action !== 'string'))) return bad()
  if (value.issue !== undefined && (!isDocument(value.issue) || typeof value.issue.stage !== 'string' || !Object.hasOwn(previewStages, value.issue.stage) || typeof value.issue.message !== 'string')) return bad()
  const request = direction === 'request'
  const foreignFields = request ? ['image_result', 'client_response'] : ['image_request', 'provider_request', 'original_image_request', 'rule_changes', 'omitted_fields']
  if (foreignFields.some(key => value[key] !== undefined)) return bad()
  const issue = value.issue as { stage: string } | undefined
  const stages = request ? ['input', 'decode', 'rules', 'encode'] : ['input', 'response_decode', 'response_encode']
  if (issue && !stages.includes(issue.stage)) return bad()
  const intermediate = request ? value.image_request : value.image_result
  const encoded = request ? value.provider_request : value.client_response
  if (value.compatible ? !intermediate || !encoded || issue : !issue) return bad()
  return value as ImageConversionPreviewResult
}
