import { CodeBlock } from './code-block'
import './http-response-document.css'

export type HTTPRequestDocumentData = {
  method: string
  path: string
  contentType: string
  headers: Record<string, string>
  body: string
  bodyState: 'complete' | 'empty' | 'too_large' | 'invalid_json' | 'non_json' | 'interrupted' | 'not_recorded'
  url?: string
  bodyTitle?: string
  headersTitle?: string
}

const stateMessages: Record<HTTPRequestDocumentData['bodyState'], string> = {
  complete: '请求体为空',
  empty: '无请求体',
  too_large: '请求体超过采集上限，未保存原文',
  invalid_json: '请求体无法解析为有效 JSON',
  non_json: '非 JSON 请求体',
  interrupted: '请求传输中断，未保存完整正文',
  not_recorded: '未采集请求体',
}

export function HttpRequestDocument({ request }: { request: HTTPRequestDocumentData }) {
  const hasBody = request.bodyState === 'complete' && !!request.body
  const headersJSON = JSON.stringify(request.headers ?? {}, null, 2)
  const shortContentType = request.contentType ? request.contentType.split(';')[0].trim() : ''
  return <div className="m2-http-response-document">
    <div className="m2-http-summary-bar">
      <span className="m2-http-badge is-method">{request.method}</span>
      <code className="m2-http-endpoint">{request.url ?? request.path}</code>
      {shortContentType && <span className="m2-http-ct">{shortContentType}</span>}
    </div>
    <CodeBlock title={request.headersTitle ?? '请求头'} value={headersJSON} format="json" />
    {hasBody
      ? <CodeBlock title={request.bodyTitle ?? '请求体'} value={request.body} format="json" />
      : <div className="m2-http-empty-body"><strong>{request.bodyTitle ?? '请求体'}</strong><span>{stateMessages[request.bodyState]}</span></div>}
  </div>
}
