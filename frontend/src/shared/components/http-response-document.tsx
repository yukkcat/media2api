import { CodeBlock } from './code-block'
import './http-response-document.css'

export type HTTPResponseDocumentData = {
  method: string
  path: string
  status: number
  headers: Record<string, string>
  body: string
  bodyState: 'pending' | 'complete' | 'interrupted' | 'empty' | 'too_large' | 'invalid_json' | 'non_json'
  contentType?: string
  createdAt?: string
  mediaOmitted?: boolean
  truncated?: boolean
}

type Props = {
  response: HTTPResponseDocumentData
  context?: string
  jsonTitle?: string
  statusLabel?: string
  error?: string
}

function bodyMessage(state: HTTPResponseDocumentData['bodyState'], status: number) {
  if (state === 'interrupted' && status === 499) {
    return '下游客户端提前断开连接（HTTP 499），网关未发出响应正文'
  }
  return ({
    pending: '正在接收响应体…',
    interrupted: '响应传输中断，未保存完整正文',
    empty: '无响应体',
    too_large: '响应体超过采集上限，未保存原文',
    invalid_json: '响应体无法解析为有效 JSON',
    non_json: '非 JSON 响应体',
    complete: '无响应体',
  } as const)[state]
}

export function HttpResponseDocument({ response, jsonTitle, statusLabel, error }: Props) {
  const contentType = response.contentType || response.headers['content-type'] || response.headers['Content-Type']
  const shortContentType = contentType ? contentType.split(';')[0].trim() : ''
  const hasJSONBody = response.bodyState === 'complete' && !!response.body
  const headersJSON = JSON.stringify(response.headers ?? {}, null, 2)
  const statusTone = response.status >= 400 ? 'is-error' : response.status >= 300 ? 'is-warn' : 'is-ok'

  return <div className="m2-http-response-document">
    <div className="m2-http-summary-bar">
      <span className={`m2-http-badge ${statusTone}`}>{statusLabel || `HTTP ${response.status}`}</span>
      <span className="m2-http-badge is-method">{response.method}</span>
      <code className="m2-http-endpoint">{response.path}</code>
      {shortContentType && <span className="m2-http-ct">{shortContentType}</span>}
    </div>
    {error && <p className="m2-http-response-note is-error" role="alert">{error}</p>}
    <CodeBlock title="响应头" value={headersJSON} format="json" />
    {hasJSONBody
      ? <CodeBlock title={jsonTitle ?? '响应体'} value={response.body} format="json" />
      : <div className="m2-http-empty-body" role={response.bodyState === 'pending' ? 'status' : undefined}><strong>{jsonTitle ?? '响应体'}</strong><span>{bodyMessage(response.bodyState, response.status)}</span></div>}
  </div>
}
