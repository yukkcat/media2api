import { useState } from 'react'
import { Copy, ExternalLink, Eye, Image, Link2, RefreshCw } from 'lucide-react'
import { Button } from './primitives'
import type { UsageExchange, UsageProviderExchange } from '@/shared/domain/usage'

const record = (value: unknown) => value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
const list = (value: unknown): unknown[] => Array.isArray(value) ? value : []

export function livePublicImageURL(value: unknown): URL | undefined {
  if (typeof value !== 'string' || !value.startsWith('https://') || /[#\\\s]|\[redacted\]/i.test(value)) return
  try {
    const url = new URL(value), host = url.hostname.toLowerCase().replace(/\.$/, '')
    if (url.username || url.password || url.port || host === location.hostname.toLowerCase() ||
      !/^(?:[a-z0-9-]+\.)+[a-z][a-z0-9-]*$/.test(host) ||
      /\.(?:localhost|local|internal|lan|home|arpa|test|invalid)$/.test(host)) return
    return url
  } catch { return }
}

export type ExtractedImageLink = {
  displayUrl: string
  hostname: string
  redacted: boolean
  liveUrl?: URL
}

function parseDisplayImageLink(value: unknown): ExtractedImageLink | undefined {
  if (typeof value !== 'string') return
  const trimmed = value.trim()
  if (!/^https?:\/\//i.test(trimmed) || trimmed === '[redacted]' || /\s/.test(trimmed)) return
  try {
    const parsed = new URL(trimmed)
    if (!parsed.hostname) return
    const redacted = /\[redacted\]/i.test(trimmed)
    return {
      displayUrl: trimmed,
      hostname: parsed.hostname,
      redacted,
      liveUrl: livePublicImageURL(trimmed),
    }
  } catch {
    return
  }
}

export function extractPublicImageURLsFromBody(body?: string, bodyState?: string): URL[] {
  const urls = new Map<string, URL>()
  if (bodyState !== 'complete' || !body) return []
  const add = (value: unknown) => {
    const url = livePublicImageURL(value)
    if (url && urls.size < 8) urls.set(url.href, url)
  }
  try {
    const root = record(JSON.parse(body))
    for (const output of list(root.data)) add(record(output).url)
    for (const output of list(root.images)) add(typeof output === 'string' ? output : record(output).url)
    for (const output of list(root.image_urls)) add(output)
    for (const output of list(record(root.output).results)) add(record(output).url)
    for (const candidate of list(root.candidates)) {
      for (const part of list(record(record(candidate).content).parts)) {
        const p = record(part), file = record(p.fileData ?? p.file_data), mime = file.mimeType ?? file.mime_type
        if (typeof mime === 'string' && mime.toLowerCase().startsWith('image/')) add(file.fileUri ?? file.file_uri)
      }
    }
  } catch { /* Unreadable or redacted captures do not provide preview links. */ }
  return [...urls.values()]
}

export function extractDisplayImageLinksFromBody(body?: string, bodyState?: string): ExtractedImageLink[] {
  const links = new Map<string, ExtractedImageLink>()
  if (bodyState !== 'complete' || !body) return []
  const add = (value: unknown) => {
    const link = parseDisplayImageLink(value)
    if (link && links.size < 8) links.set(link.displayUrl, link)
  }
  try {
    const root = record(JSON.parse(body))
    for (const output of list(root.data)) add(record(output).url)
    for (const output of list(root.images)) add(typeof output === 'string' ? output : record(output).url)
    for (const output of list(root.image_urls)) add(output)
    for (const output of list(record(root.output).results)) add(record(output).url)
    for (const candidate of list(root.candidates)) {
      for (const part of list(record(record(candidate).content).parts)) {
        const p = record(part), file = record(p.fileData ?? p.file_data), mime = file.mimeType ?? file.mime_type
        if (typeof mime === 'string' && mime.toLowerCase().startsWith('image/')) add(file.fileUri ?? file.file_uri)
      }
    }
  } catch { /* Ignore non-JSON captures. */ }
  return [...links.values()]
}

function outputURLs(exchange: UsageProviderExchange) {
  return extractPublicImageURLsFromBody(exchange.response_body, exchange.response_body_state)
}

function SandboxedExternalImage({ url, title, autoLoad = false, fit = 'contain' }: { url: URL; title: string; autoLoad?: boolean; fit?: 'contain' | 'cover' }) {
  const [state, setState] = useState<'idle' | 'loading' | 'ready' | 'failed'>(autoLoad ? 'loading' : 'idle')
  if (state === 'idle' || state === 'failed') return <div className="m2-external-preview-fallback">
    <Image size={18} aria-hidden="true" />
    <span>{state === 'failed' ? '图片不可访问，链接可能已过期。' : title}</span>
    <Button size="sm" variant="quiet" onClick={() => setState('loading')}>
      {state === 'failed' ? <RefreshCw size={14} /> : <Eye size={14} />}{state === 'failed' ? `重试${title}` : `预览${title}`}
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
    srcDoc={`<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${url.origin}; style-src 'unsafe-inline'"><style>html,body{margin:0;height:100%;background:transparent}img{display:block;width:100%;height:100%;object-fit:${fit}}</style><img src="${src}" alt="${title}" referrerpolicy="no-referrer" ${cors}>`}
    onLoad={event => {
      setState(event.currentTarget.contentDocument?.images[0]?.naturalWidth ? 'ready' : 'failed')
    }}
  />
}

export function DirectUrlTableThumbnail({ rawUrl, index, total, onOpen }: { rawUrl: string; index: number; total: number; onOpen: () => void }) {
  const link = parseDisplayImageLink(rawUrl)
  const [failed, setFailed] = useState(false)
  const label = total > 1
    ? `查看第 ${index + 1} / ${total} 张直通图片 (${link?.displayUrl ?? rawUrl})`
    : `查看直通图片 (${link?.displayUrl ?? rawUrl})`
  const live = !failed ? link?.liveUrl : undefined
  const src = live ? live.href.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll('<', '&lt;') : ''
  const cors = 'credentialless' in HTMLIFrameElement.prototype ? '' : 'crossorigin="anonymous"'

  return <div className="m2-usage-preview-frame is-direct-url">
    <button type="button" className="m2-usage-preview-thumb" onClick={onOpen} aria-label={label} title={link?.displayUrl ?? rawUrl}>
      {live ? (
        <iframe
          className="m2-usage-preview-iframe"
          title={`直通缩略图 ${index + 1}`}
          tabIndex={-1}
          aria-hidden="true"
          {...{ credentialless: true }}
          sandbox="allow-same-origin"
          referrerPolicy="no-referrer"
          srcDoc={`<!doctype html><meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src ${live.origin}; style-src 'unsafe-inline'"><style>html,body{margin:0;height:100%;overflow:hidden;background:transparent}img{display:block;width:100%;height:100%;object-fit:cover}</style><img src="${src}" alt="" referrerpolicy="no-referrer" ${cors}>`}
          onLoad={event => {
            if (!event.currentTarget.contentDocument?.images[0]?.naturalWidth) setFailed(true)
          }}
        />
      ) : (
        <span className="m2-usage-preview-url-chip" aria-hidden="true"><Link2 size={14} /></span>
      )}
    </button>
  </div>
}

export function DirectExternalImagePreview({ previewUrls, exchanges, providerExchanges, deliveryLabel, onCopy }: {
  previewUrls?: string[]
  exchanges?: UsageExchange[]
  providerExchanges?: UsageProviderExchange[]
  deliveryLabel: string
  onCopy?: (url: string) => void
}) {
  const links = new Map<string, ExtractedImageLink>()
  for (const raw of previewUrls ?? []) {
    const parsed = parseDisplayImageLink(raw)
    if (parsed && links.size < 8) links.set(parsed.displayUrl, parsed)
  }
  for (const ex of exchanges ?? []) {
    for (const item of extractDisplayImageLinksFromBody(ex.body, ex.body_state)) {
      if (links.size < 8 && !links.has(item.displayUrl)) links.set(item.displayUrl, item)
    }
  }
  if (links.size === 0) {
    for (const ex of providerExchanges ?? []) {
      if (ex.operation === 'cancel') continue
      for (const item of extractDisplayImageLinksFromBody(ex.response_body, ex.response_body_state)) {
        if (links.size < 8 && !links.has(item.displayUrl)) links.set(item.displayUrl, item)
      }
    }
  }
  const items = [...links.values()]
  if (!items.length) {
    return <div className="m2-usage-direct-delivery-bar">
      <span>图片已按 <strong>{deliveryLabel}</strong> 直接返回客户端，平台未落盘保存副本</span>
    </div>
  }
  const countMode = items.length === 1 ? 'single' : items.length === 2 ? 'pair' : 'grid'
  return <div className="m2-external-preview-section">
    <div className={`m2-usage-artifacts is-${countMode}`}>
      {items.map((item, index) => <article key={item.displayUrl} className="m2-usage-artifact">
        <div className="m2-usage-artifact-frame">
          {items.length > 1 && <span className="m2-usage-artifact-index" aria-hidden="true">{index + 1}/{items.length}</span>}
          {item.liveUrl ? (
            <SandboxedExternalImage url={item.liveUrl} title={`直通图片 ${index + 1}`} autoLoad />
          ) : (
            <div className="m2-external-preview-fallback">
              <Link2 size={18} aria-hidden="true" />
              <span>{item.redacted ? '链接含敏感签名参数已脱敏，平台未保存原图副本' : '源站链接受跨域或网络限制无法内嵌预览'}</span>
            </div>
          )}
        </div>
        <div className="m2-usage-artifact-info">
          <div>
            <strong>直通图片 {index + 1}</strong>
            <span>{item.hostname}</span>
          </div>
          <div className="m2-usage-artifact-actions">
            {onCopy && <Button size="sm" variant="quiet" onClick={() => onCopy(item.displayUrl)} title="复制图片 URL"><Copy size={14} /></Button>}
            {!item.redacted && /^https?:\/\//i.test(item.displayUrl) && (
              <a className="m2-direct-url-external-link" href={item.displayUrl} target="_blank" rel="noopener noreferrer" title="新窗口打开图片链接" aria-label={`新窗口打开直通图片 ${index + 1}`}>
                <ExternalLink size={14} />
              </a>
            )}
          </div>
        </div>
        <div className="m2-direct-url-box">
          <code title={item.displayUrl}>{item.displayUrl}</code>
        </div>
      </article>)}
    </div>
    <small className="m2-usage-note">图片按 {deliveryLabel} 直接返回客户端，平台未落盘保存副本</small>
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
