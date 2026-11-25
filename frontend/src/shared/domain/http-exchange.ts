/** Redacted HTTP display records shared by request viewers. */
export type RequestSnapshot = {
  method: 'GET' | 'POST'
  url: string
  path: string
  headers: Record<string, string>
  body: string
  encoding: 'none' | 'json' | 'multipart'
  truncated?: boolean
  mediaOmitted?: boolean
}
export type ResponseSnapshot = {
  method: RequestSnapshot['method']
  path: string
  status: number
  headers: Record<string, string>
  body: string
  truncated: boolean
  mediaOmitted: boolean
  bodyState?: 'pending' | 'complete' | 'interrupted'
}
export type RequestPhase = 'submit' | 'poll' | 'result' | 'cancel' | 'replay' | 'legacy'
export type RequestEventState = 'pending' | 'headers_received' | 'completed' | 'failed' | 'canceled' | 'interrupted'
export type RequestEvent = {
  id: string
  phase: RequestPhase
  startedAt: string
  endedAt?: string
  state: RequestEventState
  /** Old records can contain a response without its corresponding request. */
  request: RequestSnapshot | null
  response: ResponseSnapshot | null
  error?: string
}

export const requestPhaseLabels: Record<RequestPhase, string> = {
  submit: '提交生成请求', poll: '查询任务状态', result: '读取图片结果', cancel: '取消任务', replay: '继续原请求', legacy: '历史记录',
}
export const isRequestEventPending = (event: RequestEvent) => event.state === 'pending' || event.state === 'headers_received'
