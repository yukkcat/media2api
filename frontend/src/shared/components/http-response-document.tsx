import { CodeBlock } from './code-block'
import { Disclosure } from './disclosure'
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

function bodyMessage(state: HTTPResponseDocumentData['bodyState']) {
  return ({
    pending: '已收到响应头，正在接收正文…',
    interrupted: '响应传输已中断，未保存完整正文。',
    empty: '响应没有正文。',
    too_large: '响应正文超过记录上限，未保存正文。',
    invalid_json: '响应标记为 JSON，但正文无法解析，未保存正文。',
    non_json: '该响应不是 JSON，只记录了 HTTP 状态和安全响应头。',
    complete: '响应没有正文。',
  } as const)[state]
}

export function HttpResponseDocument({ response, context, jsonTitle, statusLabel, error }: Props) {
  const contentType = response.contentType || response.headers['content-type'] || response.headers['Content-Type']
  const hasJSONBody = response.bodyState === 'complete' && !!response.body
  const bodyTitle = jsonTitle ?? (contentType?.toLowerCase().includes('json') ? '下游响应 JSON' : '下游响应内容')

  return <div className="m2-http-response-document">
    <dl className="m2-http-response-facts">
      {context && <div><dt>调用阶段</dt><dd>{context}</dd></div>}
      <div><dt>HTTP 状态</dt><dd>{statusLabel || `HTTP ${response.status}`}</dd></div>
      <div><dt>对应调用</dt><dd><code>{response.method} {response.path}</code></dd></div>
      {contentType && <div><dt>内容格式</dt><dd>{contentType}</dd></div>}
      {response.createdAt && <div><dt>记录时间</dt><dd>{new Date(response.createdAt).toLocaleString('zh-CN')}</dd></div>}
    </dl>
    {hasJSONBody ? <CodeBlock title={bodyTitle} value={response.body} format="json" /> : <p className="m2-http-response-note" role={response.bodyState === 'pending' ? 'status' : undefined}>{bodyMessage(response.bodyState)}</p>}
    {response.mediaOmitted && <p className="m2-http-response-note">图片字节已用 &lt;IMAGE_DATA&gt; 占位，图片可在运行结果查看。</p>}
    {response.truncated && <p className="m2-http-response-note">响应较长，预览已限长。</p>}
    {error && <p className="m2-http-response-note" role="alert">本次调用错误：{error}</p>}
    <Disclosure title="响应头"><CodeBlock title="响应 Headers" value={Object.entries(response.headers).map(([name, value]) => `${name}: ${value}`).join('\n') || '未提供可展示的响应头'} /></Disclosure>
  </div>
}
