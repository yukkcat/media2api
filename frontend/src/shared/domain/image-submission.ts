import { bindExample, defaultControls, generationExample, parameterModel } from '@/shared/domain/plugin-documentation'
import type { ProtocolDocumentation } from '@/shared/domain/plugin-documentation-types'
import { protocolDisplayName } from './protocol-display'

export type Delivery = 'url' | 'base64' | 'metadata'
// The catalog can publish additional Client protocols. The four built-ins
// below have request builders in this page; the wider string type lets the
// authorization picker preserve exact custom permissions such as
// CUSTOM_CLIENT:plugin-<revision> without collapsing them to CUSTOM_CLIENT.
export type TestProtocol = string
export type BuiltinTestProtocol = 'UNIFIED_ASYNC' | 'OPENAI' | 'GEMINI' | 'MEDIA2API'
export const testProtocols: { value: TestProtocol; label: string }[] =
  ['UNIFIED_ASYNC', 'MEDIA2API', 'OPENAI', 'GEMINI'].map(value => ({ value, label: protocolDisplayName(value) }))

export function isBuiltinTestProtocol(value: string): value is BuiltinTestProtocol {
  return value === 'UNIFIED_ASYNC' || value === 'OPENAI' || value === 'GEMINI' || value === 'MEDIA2API'
}
export type ProtocolBuildContext = {
  documentation?: ProtocolDocumentation
  customTemplate?: Record<string, unknown>
  customTemplateRevision?: string
}
export type TestInput = { model: string; prompt: string; negativePrompt: string; count: number; delivery: Delivery; protocolFields?: Record<string, string>; protocolContext?: ProtocolBuildContext }
export type Artifact = { id?: string; media_type?: string; url?: string; b64_json?: string; width?: number; height?: number }
export type MultipartSubmissionBody = { kind: 'multipart'; fields: Record<string, unknown>; files: { field: string; file: string; mimeType: string }[] }
export type SubmissionBody = Record<string, unknown> | MultipartSubmissionBody

export function retryDelay(value: string | null, now = Date.now()): number {
  if (!value?.trim()) return 1500
  const trimmed = value.trim()
  const milliseconds = /^\d+$/.test(trimmed) ? Number(trimmed) * 1000 : Date.parse(trimmed) - now
  return Number.isFinite(milliseconds) ? Math.max(1500, milliseconds) : 1500
}

export function buildImageRequest(model: string, prompt: string, negativePrompt: string, count: number, delivery: Delivery) {
  return { model: model.trim(), media_kind: 'image', operation: 'generate', input: { prompt: prompt.trim(), ...(negativePrompt.trim() ? { negative_prompt: negativePrompt.trim() } : {}) }, output: { count, delivery: delivery === 'metadata' ? 'artifact' : delivery } }
}

function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('协议定义返回了无效对象。')
  return value as Record<string, unknown>
}

function normalizedFieldName(value: string): string {
  return value.replace(/[^a-z0-9]/gi, '').toLowerCase()
}

const countFieldNames = new Set(['n', 'count', 'num', 'numimages', 'numberofimages', 'numvariations', 'samplecount'])

function containsNamedField(value: unknown, names: Set<string>): boolean {
  if (Array.isArray(value)) return value.some(item => containsNamedField(item, names))
  if (!value || typeof value !== 'object') return false
  return Object.entries(value as Record<string, unknown>).some(([key, child]) => names.has(normalizedFieldName(key)) || containsNamedField(child, names))
}

export function supportsDocumentedCount(value: unknown): boolean {
  return containsNamedField(value, countFieldNames)
}

export function supportsDocumentedDelivery(value: unknown): boolean {
  return containsNamedField(value, new Set(['responseformat', 'delivery']))
}

export function supportsDocumentedNegativePrompt(value: unknown): boolean {
  return containsNamedField(value, new Set(['negativeprompt']))
}

export function isDocumentedCountField(value: string): boolean {
  return countFieldNames.has(normalizedFieldName(value))
}

type PathPart = string | number

function pathParts(path: string): PathPart[] {
  const trimmed = path.trim()
  if (!trimmed) return []
  if (trimmed.startsWith('/')) return trimmed.slice(1).split('/').filter(Boolean).map(part => part.replace(/~1/g, '/').replace(/~0/g, '~')).map(part => /^\d+$/.test(part) ? Number(part) : part)
  const parts: PathPart[] = []
  let index = 0
  while (index < trimmed.length) {
    const start = index
    while (index < trimmed.length && trimmed[index] !== '.' && trimmed[index] !== '[') index++
    if (start === index) return []
    parts.push(trimmed.slice(start, index))
    while (index < trimmed.length && trimmed[index] === '[') {
      const close = trimmed.indexOf(']', index + 1)
      if (close < 0 || close === index + 1 || !/^\d+$/.test(trimmed.slice(index + 1, close))) return []
      parts.push(Number(trimmed.slice(index + 1, close)))
      index = close + 1
    }
    if (index < trimmed.length) {
      if (trimmed[index] !== '.') return []
      index++
    }
  }
  return parts
}

function putPath(target: Record<string, unknown>, path: string, value: unknown) {
  const parts = pathParts(path)
  if (!parts.length) return
  let current: unknown = target
  parts.forEach((part, index) => {
    const last = index === parts.length - 1
    const nextPart = parts[index + 1]
    if (Array.isArray(current)) {
      if (typeof part !== 'number') return
      if (last) { current[part] = value; return }
      if (!current[part] || typeof current[part] !== 'object') current[part] = typeof nextPart === 'number' ? [] : {}
      current = current[part]
      return
    }
    if (!current || typeof current !== 'object') return
    const objectCurrent = current as Record<string, unknown>
    const key = String(part)
    if (last) { objectCurrent[key] = value; return }
    if (!objectCurrent[key] || typeof objectCurrent[key] !== 'object') objectCurrent[key] = typeof nextPart === 'number' ? [] : {}
    current = objectCurrent[key]
  })
}

function customTemplateSubmission(protocol: string, input: TestInput): { path: string; body: SubmissionBody; headers: Record<string, string> } {
  const context = input.protocolContext
  const template = context?.customTemplate
  const revision = context?.customTemplateRevision ?? protocol.slice('CUSTOM_CLIENT:'.length)
  if (!template || !revision) throw new Error('自定义协议定义尚未加载，请刷新协议列表后重试。')
  const request = object(template.request)
  const body: Record<string, unknown> = {}
  const fields = input.protocolFields ?? {}
  const field = (name: string) => typeof request[name] === 'string' ? String(request[name]) : ''
  const required = (name: string, value: unknown) => { const path = field(name); if (path && value !== undefined && value !== '') putPath(body, path, value) }
  required('model_path', input.model.trim())
  required('prompt_path', input.prompt.trim())
  required('negative_prompt_path', input.negativePrompt.trim())
  required('count_path', input.count)
  const size = fields.size?.trim()
  if (size && /^\d+x\d+$/i.test(size)) {
    const [width, height] = size.toLowerCase().split('x').map(Number)
    if (field('size_path')) required('size_path', size)
    else {
      required('width_path', width)
      required('height_path', height)
    }
  }
  required('aspect_ratio_path', fields.ratio ?? fields.aspect_ratio)
  required('quality_path', fields.quality)
  required('delivery_path', fields.delivery ?? (input.delivery === 'metadata' ? 'metadata' : input.delivery))
  if (fields.provider_options) {
    const path = field('provider_options_path')
    if (path) {
      try { putPath(body, path, JSON.parse(fields.provider_options)) } catch { throw new Error('供应商扩展参数必须是有效 JSON。') }
    }
  }
  return { path: `/v1/custom/${encodeURIComponent(revision)}/jobs`, body, headers: {} }
}

const omitted = Symbol('omitted')

function replaceDocumentedValue(key: string, path: string[], value: unknown, input: TestInput): unknown | typeof omitted {
  const normalized = normalizedFieldName(key)
  if (normalized === 'model' || normalized === 'modelid' || normalized === 'modelname' || normalized === 'reqkey') return input.model.trim()
  if (normalized === 'prompt' || normalized === 'prompttext' || normalized === 'textprompt') return input.prompt.trim()
  if (normalized === 'text' && path.some(part => ['contents', 'parts', 'messages', 'instances', 'input', 'content'].includes(normalizedFieldName(part)))) return input.prompt.trim()
  if (normalized === 'negativeprompt') return input.negativePrompt.trim() ? input.negativePrompt.trim() : omitted
  if (countFieldNames.has(normalized)) return input.count
  if (normalized === 'delivery') return input.delivery === 'metadata' ? 'artifact' : input.delivery
  if (normalized === 'responseformat') {
    if (input.delivery === 'base64') return 'b64_json'
    if (input.delivery === 'url') return 'url'
    return value
  }
  return value
}

function replaceDocumentedInputs(value: unknown, path: string[], input: TestInput): unknown {
  if (Array.isArray(value)) return value.map((item, index) => replaceDocumentedInputs(item, [...path, String(index)], input))
  if (!value || typeof value !== 'object') return value
  const result: Record<string, unknown> = {}
  for (const [key, child] of Object.entries(value as Record<string, unknown>)) {
    const next = replaceDocumentedValue(key, path, child, input)
    if (next === omitted) continue
    result[key] = replaceDocumentedInputs(next, [...path, key], input)
  }
  return result
}

function documentedSubmission(protocol: TestProtocol, input: TestInput, documentation: ProtocolDocumentation): { path: string; body: SubmissionBody; headers: Record<string, string> } {
  const model = parameterModel(documentation, input.model, input.protocolFields?.parameter_model)
  const example = generationExample(documentation)
  if (!model && documentation.models.length) throw new Error('请选择参数参考模型，公共模型别名不能自动推断供应商参数。')
  if (!example || (example.request.body.kind !== 'json' && example.request.body.kind !== 'multipart')) throw new Error('该协议没有可用于测试的图片生成请求示例。')
  const fields = { ...(input.protocolFields ?? {}) }
  // Restore legacy drafts through declared bindings, never guessed aliases.
  for (const binding of example.bindings ?? []) {
    const target = binding.path.at(-1)!
    if (!binding.transform && fields[binding.source] === undefined && fields[target] !== undefined) fields[binding.source] = fields[target]
  }
  const selections = { ...defaultControls(model), ...fields, count: String(input.count) }
  const requestExample = structuredClone(example)
  requestExample.request.endpoint = requestExample.request.endpoint.replaceAll('{{model}}', encodeURIComponent(input.model.trim()))
  const bound = bindExample(requestExample, model, selections)
  const requestBody = bound.request.body
  if (requestBody.kind !== 'json' && requestBody.kind !== 'multipart') throw new Error('该协议没有可用于测试的图片生成请求示例。')
  const body = requestBody.kind === 'json'
    ? structuredClone(requestBody.payload) as Record<string, unknown>
    : structuredClone(requestBody.fields) as Record<string, unknown>
  const finalBody = replaceDocumentedInputs(body, [], input) as Record<string, unknown>
  if (JSON.stringify(finalBody).includes('your-image-host.example') || (requestBody.kind === 'json' && requestBody.inlineImages?.length)) throw new Error('生成示例包含占位参考图，不能用于真实文生图请求。')
  // Platform examples may omit optional fields that the public API supports.
  if (protocol === 'MEDIA2API' && input.negativePrompt.trim()) finalBody.negative_prompt = input.negativePrompt.trim()
  if (protocol === 'UNIFIED_ASYNC' && input.negativePrompt.trim()) object(finalBody.input).negative_prompt = input.negativePrompt.trim()
  const endpoint = new URL(bound.request.endpoint)
  // These client protocols identify the public model in the URL. Documentation
  // examples contain a sample public ID, independent of their vendor model facts.
  const modelPaths: Record<string, RegExp> = {
    GEMINI: new RegExp('^(/v1beta/models/)[^/]+(:generateContent)$'),
    FLUX_IMAGES: new RegExp('^(/protocols/flux/v1/)[^/]+()$'),
    HUNYUAN_IMAGES: new RegExp('^(/protocols/hunyuan/v1/models/)[^/]+()$'),
    IMAGEN_IMAGES: new RegExp('^(/protocols/imagen/v1/models/)[^/]+(:predict)$'),
    IDEOGRAM_V4_IMAGES: new RegExp('^(/protocols/ideogram-v4/v1/)[^/]+(/generate)$'),
  }
  const modelPath = modelPaths[protocol]
  const pathname = modelPath
    ? endpoint.pathname.replace(modelPath, (_match, prefix: string, suffix: string) => `${prefix}${encodeURIComponent(input.model.trim())}${suffix}`)
    : endpoint.pathname
  const path = pathname + endpoint.search
  // Authentication and transport headers are supplied by request() so the
  // test runner never sends documentation placeholders such as YOUR_BFL_KEY.
  const headers = Object.fromEntries(Object.entries(bound.request.headers).filter(([key]) => !/^(authorization|x-goog-api-key|x-key|api-key|content-type)$/i.test(key)))
  if (protocol === 'STABILITY_IMAGES' || protocol === 'FIREFLY_IMAGES') {
    for (const key of Object.keys(headers)) if (key.toLowerCase() === 'x-media2api-model') delete headers[key]
    headers['X-Media2API-Model'] = input.model.trim()
  }
  if (protocol === 'OPENAI' && !Object.keys(headers).some(key => key.toLowerCase() === 'x-media2api-protocol')) {
    headers['X-Media2API-Protocol'] = 'OPENAI'
  }
  if (requestBody.kind === 'multipart') {
    const files = requestBody.files ?? []
    if (files.length) throw new Error('该协议的当前测试需要参考图上传，文本生图请选择生成示例。')
    return { path, body: { kind: 'multipart', fields: finalBody, files: [] }, headers }
  }
  return { path, body: finalBody, headers }
}

export function buildSubmission(protocol: TestProtocol, input: TestInput): { path: string; body: SubmissionBody; headers: Record<string, string> } {
  const { model, prompt, negativePrompt, count, delivery } = input
  if (protocol.startsWith('CUSTOM_CLIENT:')) return customTemplateSubmission(protocol, input)
  // A published plugin documentation is the source of truth for the connected
  // catalog, including parameter bindings for the built-in protocol IDs. Keep
  // the small hard-coded builders as the disconnected fallback.
  if (input.protocolContext?.documentation) return documentedSubmission(protocol, input, protocolContextDocumentation(input))
  if (!isBuiltinTestProtocol(protocol)) {
    throw new Error('该协议没有可用的请求字段定义，请刷新协议列表后重试。')
  }
  if (protocol === 'UNIFIED_ASYNC') return { path: '/v1/jobs', body: buildImageRequest(model, prompt, negativePrompt, count, delivery), headers: {} }
  if (delivery === 'metadata') throw new Error('仅元数据只适用于 M2A Async Jobs。')
  if (protocol === 'GEMINI') {
    if (count !== 1 || negativePrompt.trim()) throw new Error('Gemini 测试使用单张图片；此协议没有独立负面提示词字段。')
    return { path: `/v1beta/models/${encodeURIComponent(model)}:generateContent`, headers: {}, body: { contents: [{ role: 'user', parts: [{ text: prompt.trim() }] }], generationConfig: { responseModalities: ['TEXT', 'IMAGE'] } } }
  }
  if (protocol === 'OPENAI' && negativePrompt.trim()) throw new Error('OpenAI Images 没有独立负面提示词字段。')
  return { path: '/v1/images/generations', headers: { 'X-Media2API-Protocol': protocol }, body: { model: model.trim(), prompt: prompt.trim(), n: count, response_format: delivery === 'base64' ? 'b64_json' : 'url', ...(negativePrompt.trim() ? { negative_prompt: negativePrompt.trim() } : {}) } }
}

function protocolContextDocumentation(input: TestInput): ProtocolDocumentation {
  return input.protocolContext!.documentation!
}
