import { parse, stringify } from 'lossless-json'
import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'

export type TemplateKind = 'client' | 'provider'
export type TemplateRecord = Omit<components['schemas']['ProtocolTemplateRecord'], 'draft_version'> & { draft_version?: number | string }
export type TemplatePage = { data: TemplateRecord[]; next_after?: string }
export const templateLabels = { client: '用户请求格式', provider: '渠道请求格式' }
export const templateJSON = (value: unknown) => stringify(value, null, 2) ?? ''
export const lifecyclePath = (kind: TemplateKind) => `/operator/v1/${kind}-protocol-templates`
export const templatePath = (kind: TemplateKind, revision: string) => `/operator/v1/protocol-templates/${kind}/${encodeURIComponent(revision)}`

export function parseTemplate(text: string): Record<string, unknown> {
  if (new TextEncoder().encode(text).length > 65536) throw new Error('模板不能超过 64 KiB。')
  let value: unknown
  try { value = parse(text) } catch { throw new Error('模板 JSON 无效，请检查括号、引号和逗号。') }
  if (!value || typeof value !== 'object' || Array.isArray(value)) throw new Error('模板必须是 JSON 对象。')
  const definition = value as Record<string, unknown>
  if (typeof definition.revision !== 'string' || !/^[A-Za-z0-9][A-Za-z0-9._~-]{0,127}$/.test(definition.revision)) throw new Error('revision 需为 1–128 位字母、数字或 . _ ~ -，首位必须是字母或数字。')
  return definition
}

export function readTemplate(value: unknown, kind: TemplateKind, revision?: string, writing = false): TemplateRecord {
  try {
    if (!value || typeof value !== 'object') throw new Error()
    const item = value as TemplateRecord & { version?: number | string }
    if ((!writing || item.kind !== undefined) && item.kind !== kind) throw new Error()
    if (typeof item.revision !== 'string' || !item.revision || (revision && item.revision !== revision)) throw new Error()
    if (!['DRAFT', 'PUBLISHED', 'RETIRED'].includes(item.status) || typeof item.protocol !== 'string' || typeof item.adapter_revision !== 'string') throw new Error()
    if (typeof item.checksum_sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(item.checksum_sha256)) throw new Error()
    if (typeof item.created_at !== 'string' || !Number.isFinite(Date.parse(item.created_at))) throw new Error()
    const version = item.draft_version ?? item.version
    if (item.status === 'DRAFT' && (version === undefined || BigInt(operatorInt64(version).value) < 1n)) throw new Error()
    if (revision && (!item.definition || typeof item.definition !== 'object' || Array.isArray(item.definition) || item.definition.revision !== revision)) throw new Error()
    return { ...item, kind, draft_version: item.status === 'DRAFT' ? version : undefined }
  } catch { throw new OperatorError(200, 'invalid_response', writing ? '写入结果未知，请重新读取当前版本核实。' : '模板记录不完整，请刷新重试。', null, null, writing) }
}

export function readTemplatePage(value: unknown, kind: TemplateKind): TemplatePage {
  const page = value as TemplatePage
  if (!page || !Array.isArray(page.data) || (page.next_after !== undefined && typeof page.next_after !== 'string')) throw new Error('模板列表不完整，请刷新重试。')
  return { data: page.data.map(item => readTemplate(item, kind)), next_after: page.next_after }
}
