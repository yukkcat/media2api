import { useState } from 'react'
import { Eye, Image, RefreshCw } from 'lucide-react'
import { Button } from './primitives'
import type { UsageExchange, UsageProviderExchange } from '@/shared/domain/usage'

const record = (value: unknown) => value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
const list = (value: unknown): unknown[] => Array.isArray(value) ? value : []

function publicImageURL(value: unknown): URL | undefined {
  if (typeof value !== 'string' || !value.startsWith('https://') || /[#\\\s]|\[redacted\]/i.test(value)) return
  try {
    const url = new URL(value), host = url.hostname.toLowerCase().replace(/\.$/, '')
    if (url.username || url.password || url.port || host === location.hostname.toLowerCase() ||
      !/^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$/.test(host) ||
      /\.(?:localhost|local|internal|lan|home|arpa|test|invalid)$/.test(host)) return
    return url
  } catch { return }
}

export function extractPublicImageURLsFromBody(body?: string, bodyState?: string): URL[] {
  const urls = new Map<string, URL>()
  if (bodyState !== 'complete' || !body) return []
  const add = (value: unknown) => {
    const url = publicImageURL(value)
    if (url && urls.size < 8) urls.set(url.href, url)
  }
  try {
    const root = record(JSON.parse(body))
    for (const output of list(root.data)) add(record(output).url)
    for (const output of list(root.images)) add(typeof output === 'string' ? output : record(output).url)
    for (const output of list(root.image_urls)) add(output)
    for (const candidate of list(root.candidates)) {
      for (const part of list(record(record(candidate).content).parts)) {
        const p = record(part), file = record(p.fileData ?? p.file_data), mime = file.mimeType ?? file.mime_type
        if (typeof mime === 'string' && mime.toLowerCase().startsWith('image/')) add(file.fileUri ?? file.file_uri)
      }
    }
  } catch { /* Unreadable or redacted captures do not provide preview links. */ }
  return [...urls.values()]
}

function outputURLs(exchange: UsageProviderExchange) {
  return extractPublicImageURLsFromBody(exchange.response_body, exchange.response_body_state)
}

function SandboxedExternalImage({ url, title, autoLoad = false }: { url: URL; title: string; autoLoad?: boolean }) {
  const [state, setState] = useState<'idle' | 'loading' | 'ready' | 'failed'>(autoLoad ? 'loading' : 'idle')
  if (state === 'idle' || state === 'failed') return <div className="m2-external-preview-fallback">
    <Image size={18} aria-hidden="true" />
    <span>{state === 'failed' ? '外部图片链接已过期或受跨域/签名限制，平台未落盘保存副本' : title}</span>
    <Button size="sm" variant="quiet" onClick={() => setState('loading')}>
      {state === 'failed' ? <RefreshCw size={14} /> : <Eye size={14} />}{state === 'failed' ? '重试加载' : '加载预览'}
    </Button>
  </div>

  // Use an empty credential store where supported. Other browsers use anonymous
  // CORS, so a host without CORS fails closed instead of receiving user cookies.
  const src = url.href.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll('<', '&lt;')
  const cors = 'credentialless' in HTMLIFrameElement.prototype ? '' : 'crossorigin="anonymous"'
  return <iframe
    className="m2-external-preview-iframe"
    title={title}
    {...{ credentialless: true }}
    sandbox="allow-same-origin"
    referrerPolicy="no-referrer"
    srcDoc={`<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${url.origin}; style-src 'unsafe-inline'"><style>html,body{margin:0;height:100%;background:transparent}img{display:block;width:100%;height:100%;object-fit:contain}</style><img src="${src}" alt="${title}" referrerpolicy="no-referrer" ${cors}>`}
    onLoad={event => {
      setState(event.currentTarget.contentDocument?.images[0]?.naturalWidth ? 'ready' : 'failed')
    }}
  />
}

export function DirectExternalImagePreview({ exchanges, providerExchanges, deliveryLabel }: { exchanges?: UsageExchange[]; providerExchanges?: UsageProviderExchange[]; deliveryLabel: string }) {
  const urls = new Map<string, URL>()
  for (const ex of exchanges ?? []) {
    for (const url of extractPublicImageURLsFromBody(ex.body, ex.body_state)) {
      if (urls.size < 8) urls.set(url.href, url)
    }
  }
  if (urls.size === 0) {
    for (const ex of providerExchanges ?? []) {
      if (ex.operation === 'cancel') continue
      for (const url of extractPublicImageURLsFromBody(ex.response_body, ex.response_body_state)) {
        if (urls.size < 8) urls.set(url.href, url)
      }
    }
  }
  const items = [...urls.values()]
  if (!items.length) {
    return <div className="m2-usage-direct-delivery-bar">
      <span>图片已按 <strong>{deliveryLabel}</strong> 直接返回客户端，平台未落盘保存副本</span>
    </div>
  }
  return <div className="m2-external-preview-section">
    <div className="m2-usage-artifacts">
      {items.map((url, index) => <article key={url.href} className="m2-usage-artifact">
        <div className="m2-usage-artifact-frame">
          <SandboxedExternalImage url={url} title={`直通图片 ${index + 1}`} autoLoad />
        </div>
        <div className="m2-usage-artifact-info">
          <div>
            <strong>直通图片 {index + 1}</strong>
            <span>{url.hostname}</span>
          </div>
        </div>
      </article>)}
    </div>
    <small className="m2-usage-note">图片按 {deliveryLabel} 直接返回客户端，平台未落盘保存副本（上方为源站实时预览）</small>
  </div>
}

export function UndeliveredImagePreview({ exchange }: { exchange: UsageProviderExchange }) {
  const urls = outputURLs(exchange)
  if (!urls.length) return <p className="m2-provider-http-note">这次上游响应没有可预览的公开图片链接。</p>
  return <section className="m2-undelivered-images" aria-label="上游返回，未交付">
    <h4>上游返回，未交付</h4>
    {urls.map((url, index) => <SandboxedExternalImage key={url.href} url={url} title={`上游图片 ${index + 1}`} />)}
  </section>
}
