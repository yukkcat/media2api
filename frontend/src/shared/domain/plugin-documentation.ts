import type { DocControl, DocExample, DocField, DocModel, DocOperation, DocSizeRules, ProtocolDocumentation } from './plugin-documentation-types'

const forbidden = new Set(['__proto__', 'prototype', 'constructor'])
function object(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('Expected object')
  return value as Record<string, unknown>
}
function string(value: unknown): asserts value is string {
  if (typeof value !== 'string') throw new Error('Expected string')
}
function array(value: unknown): unknown[] {
  if (!Array.isArray(value) || value.length > 64) throw new Error('Expected bounded array')
  return value
}
function strings(value: unknown) { array(value).forEach(string) }
function json(value: unknown, depth = 0): void {
  if (depth > 32) throw new Error('Too deeply nested')
  if (value === null || typeof value === 'boolean') return
  if (typeof value === 'number' && Number.isFinite(value)) return
  if (typeof value === 'string' && new TextEncoder().encode(value).length <= 16384 && ![...value].some(char => { const code = char.charCodeAt(0); return (code < 32 && code !== 9 && code !== 10) || (code >= 127 && code <= 159) })) {
    if (/\{\{|\}\}/.test(value.replace(/\{\{[A-Za-z0-9_.-]+\}\}/g, ''))) throw new Error('Invalid template')
    return
  }
  if (Array.isArray(value)) { array(value).forEach(item => json(item, depth + 1)); return }
  const entries = Object.entries(object(value))
  if (entries.length > 64) throw new Error('Too many fields')
  for (const [key, item] of entries) {
    if (forbidden.has(key)) throw new Error('Unsafe key')
    json(key, depth + 1); json(item, depth + 1)
  }
}
export function safeDocURL(value: string): boolean {
  if (value.length > 2048 || /[\s\\{}]/.test(value)) return false
  try { const url = new URL(value); return url.protocol === 'https:' && !!url.hostname && !url.username && !url.password } catch { return false }
}
function modelRefs(value: unknown, validModels: Set<string>) {
  if (value === undefined) return
  const list = array(value)
  if (!list.length || !validModels.size) throw new Error('Invalid model refs')
  const seen = new Set<string>()
  for (const item of list) {
    string(item)
    if (!validModels.has(item) || seen.has(item)) throw new Error('Unknown or duplicate model ref')
    seen.add(item)
  }
}
function overviewFields(value: unknown) { array(value).forEach(item => { const field = object(item); string(field.name); string(field.value); if (field.models !== undefined) throw new Error('Overview fields cannot filter by model') }) }
function fields(value: unknown, validModels: Set<string>) { array(value).forEach(item => { const field = object(item); string(field.name); string(field.value); modelRefs(field.models, validModels) }) }
function links(value: unknown) {
  if (value === undefined) return
  array(value).forEach(item => { const link = object(item); string(link.label); string(link.url); if (!safeDocURL(link.url)) throw new Error('Invalid link') })
}
function path(value: unknown, wildcard = false): string[] {
  const result = array(value).map(part => {
    if (typeof part === 'number' && Number.isSafeInteger(part) && part >= 0) return String(part)
    string(part)
    if (!part || part.length > 256 || forbidden.has(part) || (!wildcard && part === '*')) throw new Error('Invalid path')
    return part
  })
  if (!result.length || result.length > 32) throw new Error('Invalid path length')
  return result
}
function endpoint(value: unknown) {
  string(value)
  if (value.split('/')[2]?.includes('{{') || !safeDocURL(value.replace(/\{\{[A-Za-z0-9_.-]+\}\}/g, 'model'))) throw new Error('Invalid endpoint')
}
function uniqueIDs(items: unknown[]): Set<string> {
  const ids = new Set<string>()
  for (const item of items) {
    const entry = object(item); string(entry.id); string(entry.label)
    if (!/^[A-Za-z0-9][A-Za-z0-9_.:/-]{0,127}$/.test(entry.id) || !entry.label.trim() || entry.label.length > 256 || forbidden.has(entry.id) || ids.has(entry.id)) throw new Error('Invalid identity')
    ids.add(entry.id)
  }
  return ids
}

function templates(value: unknown, models: unknown[]): void {
  if (typeof value === 'string') {
    for (const match of value.matchAll(/\{\{([A-Za-z0-9_.-]+)\}\}/g)) {
      if (match[1] !== 'model' && (!models.length || !models.every(model => Object.hasOwn(object(object(model).facts ?? {}), match[1])))) throw new Error('Unknown fact')
    }
  } else if (Array.isArray(value)) value.forEach(item => templates(item, models))
  else if (value && typeof value === 'object') Object.values(value).forEach(item => templates(item, models))
}

// Reject malformed display metadata without losing the usable plugin catalog.
// Only declarative JSON is supported; templates are string substitutions.
export function readDocumentation(value: unknown): ProtocolDocumentation | undefined {
  if (value === undefined || value === null) return undefined
  try {
    if (new TextEncoder().encode(JSON.stringify(value)).length > 128 * 1024) return undefined
    json(value)
    const doc = object(value)
    if (doc.schema_version !== 'v1') return undefined
    for (const key of ['summary', 'audience']) { string(doc[key]); if (!doc[key].trim()) throw new Error('Missing documentation field') }
    if (doc.guide_markdown !== undefined) { string(doc.guide_markdown); if (!doc.guide_markdown.trim()) throw new Error('Blank guide markdown') }
    overviewFields(doc.overview); links(doc.links)
    const models = array(doc.models); const modelIDs = uniqueIDs(models)
    templates(doc, models)
    for (const value of models) {
      const model = object(value)
      if (model.facts !== undefined) Object.values(object(model.facts)).forEach(string)
      if (model.notes !== undefined) strings(model.notes)
      const controls = array(model.controls); const ids = uniqueIDs(controls)
      for (const value of controls) {
        const control = object(value); string(control.default)
        if (control.id === 'model') throw new Error('Reserved control')
        const options = array(control.options).map(item => { const option = object(item); string(option.value); string(option.label); if (option.group !== undefined) string(option.group); return option.value })
        if (!options.includes(control.default) || new Set(options).size !== options.length) throw new Error('Invalid default/options')
        if (control.dimensions !== undefined && typeof control.dimensions !== 'boolean') throw new Error('Invalid dimensions control')
        if (control.disabled !== undefined && typeof control.disabled !== 'boolean') throw new Error('Invalid disabled')
        if (control.help !== undefined) string(control.help)
        if (control.size_rules !== undefined) {
          const rules = object(control.size_rules)
          for (const key of ['multiple', 'max_edge', 'min_pixels', 'max_pixels', 'max_aspect_ratio']) if (typeof rules[key] !== 'number' || rules[key] < 1) throw new Error('Invalid size rules')
          for (const key of ['multiple', 'max_edge', 'min_pixels', 'max_pixels']) if (!Number.isSafeInteger(rules[key])) throw new Error('Invalid integer size rule')
          if (Number(rules.max_pixels) < Number(rules.min_pixels) || Number(rules.max_edge) < Number(rules.multiple)) throw new Error('Invalid size range')
          if (rules.experimental_above_pixels !== undefined && (typeof rules.experimental_above_pixels !== 'number' || rules.experimental_above_pixels < 0)) throw new Error('Invalid size threshold')
        }
        if (control.depends_on !== undefined && (!ids.has(String(control.depends_on)) || control.depends_on === control.id)) throw new Error('Invalid dependency')
        if (control.option_labels !== undefined) {
          if (control.depends_on === undefined) throw new Error('Labels require dependency')
          for (const group of Object.values(object(control.option_labels))) Object.values(object(group)).forEach(string)
        }
      }
    }
    const operations = array(doc.operations); uniqueIDs(operations)
    if (operations.length > 32) throw new Error('Too many operations')
    for (const value of operations) {
      const op = object(value); modelRefs(op.models, modelIDs); fields(op.fields, modelIDs); links(op.links)
    }
    const examples = array(doc.examples); uniqueIDs(examples)
    if (examples.length > 32) throw new Error('Too many examples')
    if (doc.generate_example !== undefined) {
      string(doc.generate_example)
      const selected = examples.map(object).find(item => item.id === doc.generate_example)
      if (!selected || selected.models !== undefined) throw new Error('Unknown generation example')
      const request = object(selected.request)
      if ((request.method ?? 'POST') !== 'POST' || !['json','multipart'].includes(String(object(request.body).kind))) throw new Error('Invalid generation example')
    }
    for (const value of examples) {
      const example = object(value)
      string(example.response_note); object(example.response)
      if (example.description !== undefined) string(example.description)
      modelRefs(example.models, modelIDs)
      const targetModels = example.models ? models.filter(item => (example.models as string[]).includes(String(object(item).id))) : models
      const request = object(example.request); endpoint(request.endpoint)
      const method = request.method ?? 'POST'
      if (!['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS'].includes(String(method))) throw new Error('Invalid method')
      for (const [key, val] of Object.entries(object(request.headers))) { string(val); if (/[\r\n]/.test(key + val)) throw new Error('Invalid header') }
      const body = object(request.body)
      if ((method === 'GET' || method === 'HEAD') && body.kind !== 'none') throw new Error('Body not allowed')
      const payload = body.kind === 'json' ? object(body.payload) : body.kind === 'multipart' ? object(body.fields) : undefined
      if (body.kind === 'json') {
        if (body.fields !== undefined || body.files !== undefined) throw new Error('Mixed body encoding')
        for (const value of array(body.inlineImages ?? [])) { const image = object(value); string(image.file); getPath(payload, path(image.path)) }
      } else if (body.kind === 'multipart') {
        if (body.payload !== undefined || body.inlineImages !== undefined) throw new Error('Mixed body encoding')
        Object.values(payload!).forEach(value => { if (typeof value !== 'string' && typeof value !== 'number') throw new Error('Invalid field') })
        array(body.files).forEach(value => { const file = object(value); string(file.field); string(file.file); string(file.mimeType) })
      } else if (body.kind === 'none') {
        if (['payload', 'fields', 'files', 'inlineImages'].some(key => body[key] !== undefined)) throw new Error('Unexpected body data')
      } else throw new Error('Unknown encoding')
      const boundPaths = new Set<string>()
      for (const value of array(example.bindings ?? [])) {
        const binding = object(value); string(binding.source)
        if (binding.target !== 'body' && binding.target !== 'response') throw new Error('Invalid target')
        const bindingPath = path(binding.path)
        const identity = JSON.stringify([binding.target, bindingPath])
        if (boundPaths.has(identity)) throw new Error('Duplicate binding')
        boundPaths.add(identity)
        const target = getPath(binding.target === 'body' ? payload : example.response, bindingPath)
        if (typeof target !== 'string' && typeof target !== 'number') throw new Error('Binding target must be a scalar')
        if (binding.optional !== undefined && typeof binding.optional !== 'boolean') throw new Error('Invalid optional binding')
        if (binding.source === 'model' && binding.optional) throw new Error('Model binding cannot be optional')
        if (binding.omit_values !== undefined) strings(binding.omit_values)
        if (!targetModels.length) throw new Error('Bindings require a model')
        let matchedControls = 0
        for (const value of targetModels) {
          const model = object(value)
          const control = binding.source === 'model' ? undefined : array(model.controls).map(object).find(control => control.id === binding.source)
          if (binding.source !== 'model' && !control) {
            if (binding.optional) continue
            throw new Error('Unknown control')
          }
          matchedControls++
          const transform = binding.transform
          if (transform !== undefined) {
            if (!['width', 'height', 'size_star', 'size_colon'].includes(String(transform)) || !(control?.dimensions || control?.size_rules)) throw new Error('Invalid geometry transform')
            if (['width', 'height'].includes(String(transform)) !== (typeof target === 'number')) throw new Error('Invalid transform target')
            for (const option of array(control!.options).map(object)) {
              const value = String(option.value)
              if (value === 'custom' || (binding.omit_values as string[] | undefined)?.includes(value)) continue
              if (!/^[1-9]\d*x[1-9]\d*$/.test(value) || !Number.isSafeInteger(value.split('x').map(Number).reduce((a,b) => a*b))) throw new Error('Invalid dimensions option')
            }
          }
          if (typeof target === 'number' && transform === undefined) {
            if (control?.size_rules || control?.dimensions) throw new Error('Dimensions cannot bind to a numeric field')
            const options = control ? array(control.options).map(option => object(option).value) : [model.id]
            for (const option of options) {
              string(option)
              if ((binding.omit_values as string[] | undefined)?.includes(option)) continue
              if (!option.trim() || !Number.isFinite(Number(option))) throw new Error('Invalid numeric binding option')
            }
          }
        }
        if (binding.source !== 'model' && matchedControls === 0) throw new Error('Unknown control')
      }
      if (example.response_images !== undefined) {
        const images = object(example.response_images); path(images.path, true); string(images.data_field); path(images.data_field.split('.'))
        for (const key of ['mime_field', 'skip_field']) if (images[key] !== undefined) { string(images[key]); path(images[key].split('.')) }
        if (images.mime_type !== undefined) string(images.mime_type)
      }
    }
    return structuredClone(value) as ProtocolDocumentation
  } catch { return undefined }
}

function getPath(value: unknown, parts: string[]): unknown {
  let current = value
  for (const part of parts) {
    if (!current || typeof current !== 'object' || !Object.hasOwn(current, part) || forbidden.has(part)) throw new Error('Missing path')
    current = (current as Record<string, unknown>)[part]
  }
  return current
}
function deletePath(value: unknown, parts: string[]) {
  const ancestors: { parent: Record<string, unknown>; key: string; child: Record<string, unknown> }[] = []
  let current = value
  for (const part of parts.slice(0, -1)) {
    if (!current || typeof current !== 'object' || Array.isArray(current)) return
    const parent = current as Record<string, unknown>
    const child = parent[part]
    if (!child || typeof child !== 'object' || Array.isArray(child)) return
    ancestors.push({ parent, key: part, child: child as Record<string, unknown> })
    current = child
  }
  if (!current || typeof current !== 'object' || Array.isArray(current)) return
  delete (current as Record<string, unknown>)[parts.at(-1)!]
  for (const { parent, key, child } of ancestors.reverse()) {
    if (Object.keys(child).length) break
    delete parent[key]
  }
}
export function substitute(text: string, model?: DocModel): string {
  const facts: Record<string, string> = { ...model?.facts, model: model?.id ?? '' }
  return text.replace(/\{\{([A-Za-z0-9_.-]+)\}\}/g, (match, key: string) => Object.hasOwn(facts, key) ? facts[key] : match)
}
export function defaultControls(model?: DocModel): Record<string, string> {
  return Object.fromEntries(model?.controls.map(control => [control.id, control.default]) ?? [])
}
export function sizeError(rules: DocSizeRules, size: string): string | null {
  if (size === 'auto') return null
  if (!/^[1-9]\d*x[1-9]\d*$/.test(size)) return '请输入正整数宽高，例如 2048 × 1536。'
  const [width, height] = size.split('x').map(Number); const pixels = width * height
  if (!Number.isSafeInteger(pixels)) return '尺寸过大，请输入有效的像素宽高。'
  if (width % rules.multiple || height % rules.multiple) return `宽和高都必须是 ${rules.multiple} 的倍数。`
  if (Math.max(width, height) > rules.max_edge) return `单边尺寸不能超过 ${rules.max_edge} 像素。`
  if (pixels < rules.min_pixels || pixels > rules.max_pixels) return `总像素应在 ${rules.min_pixels.toLocaleString('en-US')}–${rules.max_pixels.toLocaleString('en-US')} 之间。`
  if (Math.max(width, height) / Math.min(width, height) > rules.max_aspect_ratio) return `长边与短边的比例不能超过 ${rules.max_aspect_ratio}:1。`
  return null
}
export function controlError(control: DocControl, value: string): string | null {
  if (control.size_rules) return sizeError(control.size_rules, value)
  if (control.dimensions && !control.options.some(option => option.value === value)) {
    return /^[1-9]\d*x[1-9]\d*$/.test(value) && Number.isSafeInteger(value.split('x').map(Number).reduce((a, b) => a * b)) ? null : '请输入正整数宽高，例如 2048 × 1536。'
  }
  return control.options.some(option => option.value === value) ? null : '请选择支持的参数。'
}
export function exampleControls(example: DocExample, model?: DocModel): DocControl[] {
  if (!model) return []
  const controls = new Map(model.controls.map(control => [control.id, control]))
  const required = new Set<string>()
  function include(id: string) {
    const control = controls.get(id)
    if (!control || required.has(id)) return
    required.add(id)
    if (control.depends_on) include(control.depends_on)
  }
  for (const binding of example.bindings ?? []) include(binding.source)
  return model.controls.filter(control => required.has(control.id))
}
export function examplesForModel(doc: ProtocolDocumentation, model?: DocModel): DocExample[] {
  return doc.examples.filter(item => !item.models?.length || !model || item.models.includes(model.id))
}
export function operationsForModel(doc: ProtocolDocumentation, model?: DocModel): DocOperation[] {
  return doc.operations.filter(item => !item.models?.length || !model || item.models.includes(model.id))
}
export function fieldsForModel(items: DocField[], model?: DocModel): DocField[] {
  return items.filter(item => !item.models?.length || !model || item.models.includes(model.id))
}
export function bindExample(example: DocExample, model?: DocModel, selections: Record<string, string> = {}): DocExample {
  if (example.models?.length && model && !example.models.includes(model.id)) throw new Error('当前参考模型不支持此示例场景。')
  const values = { ...defaultControls(model), ...selections }
  for (const control of exampleControls(example, model)) {
    const error = controlError(control, values[control.id])
    if (error) throw new Error(error)
  }
  const result = structuredClone(example)
  result.request.endpoint = substitute(result.request.endpoint, model)
  for (const binding of result.bindings ?? []) {
    const hasControl = binding.source === 'model' || !!model?.controls.some(control => control.id === binding.source)
    const body = result.request.body
    if (binding.target === 'body' && body.kind === 'none') throw new Error('Bodyless request cannot bind a body field')
    const target = binding.target === 'response' ? result.response : body.kind === 'json' ? body.payload : body.kind === 'multipart' ? body.fields : undefined
    const key = binding.path.at(-1)!
    if (forbidden.has(key)) throw new Error('Unsafe path')
    if (!hasControl && binding.optional) {
      deletePath(target, binding.path)
      continue
    }
    const value = binding.source === 'model' ? model?.id : values[binding.source]
    if (value === undefined) throw new Error('Missing binding value')
    if (binding.omit_values?.includes(value)) {
      deletePath(target, binding.path)
      continue
    }
    const parent = (binding.path.length === 1 ? target : getPath(target, binding.path.slice(0, -1))) as Record<string, unknown>
    if (binding.transform) {
      if (!/^[1-9]\d*x[1-9]\d*$/.test(value) || !Number.isSafeInteger(value.split('x').map(Number).reduce((a, b) => a * b))) throw new Error('Invalid dimensions binding value')
      const [width, height] = value.split('x').map(Number)
      parent[key] = binding.transform === 'width' ? width : binding.transform === 'height' ? height : value.replace('x', binding.transform === 'size_star' ? '*' : ':')
    } else if (typeof parent[key] === 'number') {
      const numeric = Number(value)
      if (!value.trim() || !Number.isFinite(numeric)) throw new Error('Invalid numeric binding value')
      parent[key] = numeric
    } else parent[key] = value
  }
  return result
}

/** Legacy packages may use the conventional generate/submit IDs, never array order. */
export function generationExample(doc?: ProtocolDocumentation): DocExample | undefined {
  if (!doc) return undefined
  const selected = doc.generate_example ? doc.examples.find(item => item.id === doc.generate_example) : doc.examples.find(item => item.id === 'generate') ?? doc.examples.find(item => item.id === 'submit')
  return selected && (selected.request.method ?? 'POST') === 'POST' && selected.request.body.kind !== 'none' ? selected : undefined
}

export function parameterModel(doc: ProtocolDocumentation | undefined, model: string, selected?: string): DocModel | undefined {
  if (!doc) return undefined
  if (selected) return doc.models.find(item => item.id === selected)
  const exact = doc.models.find(item => item.id === model)
  if (exact) return exact
  // Public model aliases commonly add a transport suffix such as `-preview`
  // while plugin documentation describes the stable provider model. Resolve
  // only an unambiguous normalized match; unknown aliases still require an
  // explicit reference model instead of guessing.
  const normalize = (value: string) => value.trim().toLowerCase().replace(/^models\//, '').replace(/-(?:preview|latest)$/, '')
  const normalized = normalize(model)
  const matches = doc.models.filter(item => normalize(item.id) === normalized)
  return matches.length === 1 ? matches[0] : (doc.models.length === 1 ? doc.models[0] : undefined)
}
