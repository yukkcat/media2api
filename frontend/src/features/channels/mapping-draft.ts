import type { ChannelModel, ChannelModelMapping } from './model-data'
import { createUUID } from '@/shared/domain/uuid'

export type MappingDraft = { key: string; public_id: string; upstream_model_id: string }

export function savedMappings(rows: ChannelModel[]): MappingDraft[] {
  return rows.map(row => ({ key: row.model.id, public_id: row.model.public_id, upstream_model_id: row.route.upstream_model_id }))
}

export function validateMappings(rows: MappingDraft[]): ChannelModelMapping[] {
  const names = new Set<string>()
  return rows.map((row, index) => {
    const public_id = row.public_id.trim(), upstream_model_id = row.upstream_model_id.trim()
    if ([public_id, upstream_model_id].some(value => !value || new TextEncoder().encode(value).length > 256 || /\p{Cc}/u.test(value))) throw new Error(`第 ${index + 1} 行需填写对外名称和上游模型，各不超过 256 字节。`)
    if (names.has(public_id)) throw new Error(`对外名称「${public_id}」重复；不同对外名称可以映射同一个上游模型。`)
    names.add(public_id)
    return { public_id, upstream_model_id }
  })
}

export function mappingJSON(rows: MappingDraft[]): string {
  return JSON.stringify(Object.fromEntries(validateMappings(rows).map(row => [row.public_id, row.upstream_model_id])), null, 2)
}

export function parseMappingJSON(source: string): MappingDraft[] {
  let value: unknown
  try { value = JSON.parse(source) } catch { throw new Error('JSON 格式不正确，请填写 { "对外名称": "上游模型" }。') }
  if (!value || typeof value !== 'object' || Array.isArray(value) || Object.values(value).some(item => typeof item !== 'string')) throw new Error('映射 JSON 必须是对象，每个值都需填写上游模型名称。')
  // JSON.parse silently keeps the last duplicate key. Inspect the flat string
  // object before accepting it, so a pasted mapping never loses a row silently.
  const tokens = source.match(/"(?:\\[\s\S]|[^"\\])*"|[{}:,]/g) ?? []
  const seen = new Set<string>()
  for (let i = 1; i < tokens.length - 1; i += 4) {
    const name = (JSON.parse(tokens[i]) as string).trim()
    if (seen.has(name)) throw new Error(`对外名称「${name}」重复，请保留一项。`)
    seen.add(name)
  }
  const rows = Object.entries(value).map(([public_id, upstream]) => ({ key: createUUID(), public_id, upstream_model_id: upstream as string }))
  validateMappings(rows)
  return rows
}

export function mappingChanges(draft: MappingDraft[], existing: ChannelModel[]) {
  const desired = validateMappings(draft)
  const byName = new Map(existing.map(row => [row.model.public_id, row]))
  const names = new Set(desired.map(row => row.public_id))
  const mappings = desired.flatMap(mapping => {
    const old = byName.get(mapping.public_id)
    if (old && old.route.upstream_model_id === mapping.upstream_model_id) return []
    return [{ ...mapping, ...(old ? { expected_revision_id: old.revision.id } : {}) }]
  })
  const remove_revision_ids = existing.filter(row => !names.has(row.model.public_id)).map(row => row.revision.id)
  return { mappings, remove_revision_ids }
}
