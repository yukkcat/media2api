import pluginCore from './newapi-plugin-core.template.txt?raw'

export type NewApiProtocol = 'openai-images' | 'm2a-openai-images' | 'gemini-images' | 'm2a-async'

export type NewApiPluginOptions = {
  baseUrl: string
  protocols: readonly NewApiProtocol[]
  asyncModelIDs: string
}

const marker = '/*__MEDIA2API_META__*/'

const labels: Record<NewApiProtocol, string> = {
  'openai-images': 'OpenAI Images',
  'm2a-openai-images': 'M2A OpenAI Images',
  'gemini-images': 'Gemini Images',
  'm2a-async': 'Media2API Async Jobs',
}

function baseURL(value: string): string {
  const raw = value.trim()
  let parsed: URL
  try { parsed = new URL(raw) } catch { throw new Error('请输入完整的 Media2API HTTP 或 HTTPS 地址。') }
  if (!['http:', 'https:'].includes(parsed.protocol) || parsed.username || parsed.password || parsed.search || parsed.hash) {
    throw new Error('Media2API 地址只支持 HTTP/HTTPS，不能包含账号、密码、查询参数或片段。')
  }
  return raw.replace(/\/+$/, '')
}

export function parseNewApiModelIDs(value: string): string[] {
  const values = value.split(/[\r\n,]/).map(item => item.trim()).filter(Boolean)
  const seen = new Set<string>()
  for (const item of values) {
    const key = item.toLowerCase()
    if (seen.has(key)) throw new Error(`模型名重复：${item}`)
    seen.add(key)
  }
  return values
}

export function buildNewApiPluginMeta(options: NewApiPluginOptions): Record<string, unknown> {
  const selected = [...new Set(options.protocols)]
  if (!selected.length) throw new Error('至少选择一种协议。')

  const asyncEnabled = selected.includes('m2a-async')
  const asyncModelIDs = asyncEnabled ? parseNewApiModelIDs(options.asyncModelIDs) : ['media2api']
  if (asyncEnabled && !asyncModelIDs.length) throw new Error('异步任务至少需要一个 New API 模型名。')

  const relay: Record<string, unknown>[] = [
    { incoming_path: '/v1/models', upstream_path: '/v1/models' },
  ]
  if (selected.includes('openai-images') || selected.includes('m2a-openai-images')) {
    relay.push(
      { incoming_path: '/v1/images/generations', upstream_path: '/v1/images/generations', converter: 'none', pass_through_body_enabled: true },
      { incoming_path: '/v1/images/edits', upstream_path: '/v1/images/edits', converter: 'none', pass_through_body_enabled: true },
    )
  }
  if (selected.includes('gemini-images')) {
    for (const version of ['v1beta', 'v1']) {
      relay.push(
        {
          incoming_path: `/${version}/models/{model}:streamGenerateContent`,
          upstream_path: `/${version}/models/{model}:streamGenerateContent?alt=sse`,
          converter: 'none',
          auth: { type: 'header', name: 'x-goog-api-key', value: '{api_key}' },
          pass_through_body_enabled: true,
        },
        {
          incoming_path: `/${version}/models/{model}:generateContent`,
          upstream_path: `/${version}/models/{model}:generateContent`,
          converter: 'none',
          auth: { type: 'header', name: 'x-goog-api-key', value: '{api_key}' },
          pass_through_body_enabled: true,
        },
      )
    }
  }

  const description = selected.map(protocol => labels[protocol]).join(', ')
  return {
    apiVersion: 1,
    key: 'media2api',
    name: { en: 'Media2API', zh: 'Media2API' },
    description: {
      en: `Route ${description} through Media2API.`,
      zh: `通过 Media2API 转发 ${description}。`,
    },
    version: '0.3.0',
    author: { name: 'Media2API', url: 'https://github.com/yukkcat/media2api' },
    baseUrl: baseURL(options.baseUrl),
    auth: 'api_key',
    fetchMode: 'per_task',
    models: asyncModelIDs,
    relay,
    ...(asyncEnabled ? {
      routes: [
        { method: 'POST', path: '/v1/jobs', type: 'submit', decode: 'createJob', render: 'jobCreated' },
        { method: 'GET', path: '/v1/jobs/:job_id', type: 'query', taskIdParam: 'job_id', render: 'jobStatus' },
        { method: 'GET', path: '/v1/jobs/:job_id/artifacts', type: 'query', taskIdParam: 'job_id', render: 'jobArtifacts' },
        { method: 'POST', path: '/v1/jobs/:job_id/cancel', type: 'query', taskIdParam: 'job_id', render: 'cancelUnsupported' },
      ],
    } : {}),
  }
}

export function generateNewApiPlugin(options: NewApiPluginOptions): string {
  const manifest = `export const meta = ${JSON.stringify(buildNewApiPluginMeta(options), null, 2)};`
  if (pluginCore.split(marker).length !== 2) throw new Error('New API 插件模板格式错误，请升级 Media2API 后重试。')
  return pluginCore.replace(marker, manifest)
}
