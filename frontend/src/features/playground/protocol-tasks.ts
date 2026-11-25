import type { TestProtocol } from './protocols'

function record(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}
function text(value: unknown): string { return typeof value === 'string' ? value : '' }

// Read the native client envelope returned by Media2API, not the upstream
// provider's envelope. These IDs always refer to the same admitted platform job.
export function readNativeTask(protocol: TestProtocol, value: unknown) {
  const root = record(value)
  let task = root
  let status = text(root.status) || text(root.task_status)
  let error = text(record(root.error).message) || text(record(root.error_response).message) || text(root.message)
  if (protocol === 'HUNYUAN_IMAGES') {
    task = record(root.Response)
    const code = String(task.JobStatusCode ?? '')
    status = code === '5' ? 'succeeded' : code === '4' || task.Error ? 'failed' : 'pending'
    error = text(record(task.Error).Message) || text(task.JobErrorMsg)
  } else if (protocol === 'JIMENG_IMAGES') {
    task = record(root.data)
    status = text(task.status)
    if ((root.code !== undefined && root.code !== 10000) || ['not_found', 'expired'].includes(status)) status = 'failed'
    else if (status === 'done') status = 'succeeded'
    if (status === 'failed' && (!error || error === 'Success')) error = '任务失败或已不可查询。'
  } else if (protocol === 'QWEN_NATIVE_IMAGES' || protocol === 'WAN_IMAGES') {
    task = record(root.output)
    status = text(task.task_status)
  } else if (protocol === 'MINIMAX_IMAGES') {
    const response = record(root.base_resp)
    if (response.status_code !== undefined && response.status_code !== 0) { status = 'failed'; error = text(response.status_msg) }
  }
  status = status.toLowerCase()
  if (status === 'task not found') status = 'failed'
  return { status, error, jobID: text(task.id) || text(task.jobId) || text(task.JobId) || text(task.task_id) }
}

export type NativePoll = { path: string; body?: Record<string, unknown>; headers?: Record<string, string> }

export function nativePoll(protocol: TestProtocol, model: string, jobID: string, value: unknown, origin: string, base64 = false): NativePoll | undefined {
  if (!jobID) return undefined
  const encoded = encodeURIComponent(jobID)
  if (protocol === 'HUNYUAN_IMAGES') return {
    path: `/protocols/hunyuan/v1/models/${encodeURIComponent(model)}`,
    body: { JobId: jobID },
    headers: { 'X-TC-Version': '2023-09-01', 'X-TC-Action': 'QueryHunyuanImageJob' },
  }
  if (protocol === 'JIMENG_IMAGES') return {
    path: '/protocols/jimeng/v1/?Action=CVSync2AsyncGetResult&Version=2022-08-31',
    body: { req_key: model, task_id: jobID, req_json: JSON.stringify({ return_url: !base64 }) },
  }
  const root = record(value)
  const candidate = text(record(record(root.links).result).href) || text(root.polling_url)
  if (candidate) {
    try {
      const url = new URL(candidate, origin)
      // Never forward a platform Key to an absolute supplier URL in a response.
      if (url.origin === new URL(origin).origin && !url.username && !url.password) return { path: `${url.pathname}${url.search}` }
    } catch { /* use the platform protocol's query endpoint below */ }
  }
  if (protocol === 'FLUX_IMAGES') return { path: `/protocols/flux/v1/get_result?id=${encoded}` }
  if (protocol === 'FIREFLY_IMAGES') return { path: `/protocols/firefly/v3/status/${encoded}` }
  if (protocol === 'ZHIPU_IMAGES') return { path: `/protocols/zhipu/v1/async-result/${encoded}` }
  if (protocol === 'QWEN_NATIVE_IMAGES' || protocol === 'WAN_IMAGES') return { path: `/protocols/${protocol === 'WAN_IMAGES' ? 'wan' : 'qwen-native'}/v1/tasks/${encoded}` }
  return undefined
}
