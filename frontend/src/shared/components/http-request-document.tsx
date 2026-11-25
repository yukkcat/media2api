import { CodeBlock } from './code-block'
import { Disclosure } from './disclosure'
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
  complete: '请求正文为空。',
  empty: '请求没有正文。',
  too_large: '请求正文超过记录上限，未保存正文。',
  invalid_json: '请求标记为 JSON，但正文无法解析，未保存正文。',
  non_json: '该请求不是 JSON，只记录了请求方法、地址和安全请求头。',
  interrupted: '请求传输已中断，未保存完整正文。',
  not_recorded: '历史记录没有采集请求正文，无法补录。',
}

export function HttpRequestDocument({ request }: { request: HTTPRequestDocumentData }) {
  const hasBody = request.bodyState === 'complete' && !!request.body
  return <div className="m2-http-response-document">
    <dl className="m2-http-response-facts">
      <div><dt>请求方法</dt><dd>{request.method}</dd></div>
      <div><dt>请求地址</dt><dd><code>{request.url ?? request.path}</code></dd></div>
      {request.contentType && <div><dt>内容格式</dt><dd>{request.contentType}</dd></div>}
    </dl>
    {hasBody ? <CodeBlock title={request.bodyTitle ?? '请求 JSON'} value={request.body} format="json" /> : <p className="m2-http-response-note">{stateMessages[request.bodyState]}</p>}
    <Disclosure title={request.headersTitle ?? '请求头'}><CodeBlock title="请求 Headers" value={Object.entries(request.headers).map(([name, value]) => `${name}: ${value}`).join('\n') || '未提供可展示的请求头'} /></Disclosure>
  </div>
}
