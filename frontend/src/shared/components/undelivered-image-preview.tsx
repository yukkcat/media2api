import { useState } from 'react'
import { Eye, RefreshCw } from 'lucide-react'
import { Button } from './primitives'
import type { UsageProviderExchange } from '@/shared/domain/usage'

const record = (value: unknown) => value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
const list = (value: unknown): unknown[] => Array.isArray(value) ? value : []

function publicImageURL(value: unknown): URL | undefined {
  if (typeof value !== 'string' || !value.startsWith('https://') || /[?#\\\s]|\[redacted\]/i.test(value)) return
  try {
    const url = new URL(value), host = url.hostname.toLowerCase().replace(/\.$/, '')
    if (url.username || url.password || url.port || host === location.hostname.toLowerCase() ||
      !/^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$/.test(host) ||
      /\.(?:localhost|local|internal|lan|home|arpa|test|invalid)$/.test(host)) return
    return url
  } catch { return }
}

function outputURLs(exchange: UsageProviderExchange) {
  const urls = new Map<string, URL>()
  if (exchange.response_body_state !== 'complete' || !exchange.response_body) return []
  const add = (value: unknown) => {
    const url = publicImageURL(value)
    if (url && urls.size < 8) urls.set(url.href, url)
  }
  try {
    const root = record(JSON.parse(exchange.response_body))
    for (const output of list(root.data)) add(record(output).url)
    for (const candidate of list(root.candidates)) {
      for (const part of list(record(record(candidate).content).parts)) {
        const p = record(part), file = record(p.fileData ?? p.file_data), mime = file.mimeType ?? file.mime_type
        if (typeof mime === 'string' && mime.toLowerCase().startsWith('image/')) add(file.fileUri ?? file.file_uri)
      }
    }
  } catch { /* Unreadable or redacted captures do not provide preview links. */ }
  return [...urls.values()]
}

function Preview({ url, index }: { url: URL; index: number }) {
  const [state, setState] = useState<'idle' | 'loading' | 'ready' | 'failed'>('idle')
  const title = `上游图片 ${index + 1}`
  if (state === 'idle' || state === 'failed') return <div>
    <Button size="sm" variant="quiet" onClick={() => setState('loading')}>
      {state === 'failed' ? <RefreshCw size={14} /> : <Eye size={14} />}{state === 'failed' ? '重试' : '预览'}{title}
    </Button>
    {state === 'failed' && <small>图片不可访问，链接可能已过期。</small>}
  </div>

  // Use an empty credential store where supported. Other browsers use anonymous
  // CORS, so a host without CORS fails closed instead of receiving user cookies.
  const src = url.href.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll('<', '&lt;')
  const cors = 'credentialless' in HTMLIFrameElement.prototype ? '' : 'crossorigin="anonymous"'
  return <iframe title={title} {...{ credentialless: true }} sandbox="allow-same-origin" referrerPolicy="no-referrer"
    srcDoc={`<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${url.origin}; style-src 'unsafe-inline'"><style>body{margin:0}img{display:block;width:100%;height:100vh;object-fit:contain}</style><img src="${src}" alt="${title}" referrerpolicy="no-referrer" ${cors}>`}
    onLoad={event => {
      setState(event.currentTarget.contentDocument?.images[0]?.naturalWidth ? 'ready' : 'failed')
    }} />
}

export function UndeliveredImagePreview({ exchange }: { exchange: UsageProviderExchange }) {
  const urls = outputURLs(exchange)
  if (!urls.length) return <p className="m2-provider-http-note">这次上游响应没有可预览的公开图片链接。</p>
  return <section className="m2-undelivered-images" aria-label="上游返回，未交付">
    <h4>上游返回，未交付</h4>
    {urls.map((url, index) => <Preview key={url.href} url={url} index={index} />)}
  </section>
}
