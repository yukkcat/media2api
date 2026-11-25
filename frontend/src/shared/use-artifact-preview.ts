import { useEffect, useRef, useState } from 'react'
import { useOperatorSession } from '@/app/session'
import { OperatorError } from '@/shared/api/transport'
import type { UsageArtifact } from '@/shared/domain/usage'

type Options = { rootMargin?: string; enabled?: boolean }

/** Shared lazy image loading for media lists, usage logs, and detail views. */
export function useArtifactPreview(artifact: UsageArtifact, basePath: string, { rootMargin = '300px', enabled = true }: Options = {}) {
  const { api } = useOperatorSession()
  const frame = useRef<HTMLDivElement>(null)
  const [url, setURL] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [visible, setVisible] = useState(false)
  const [retry, setRetry] = useState(0)
  const external = artifact.content_status === 'EXTERNAL' && artifact.retention_status === 'UNMANAGED'
  const available = external || (artifact.content_status === 'AVAILABLE' && artifact.retention_status === 'RETAINED')

  useEffect(() => {
    if (!enabled || !available) return
    const element = frame.current
    if (!element) return
    if (!('IntersectionObserver' in window)) { setVisible(true); return }
    const observer = new IntersectionObserver(entries => {
      if (entries.some(entry => entry.isIntersecting)) {
        setVisible(true)
        observer.disconnect()
      }
    }, { rootMargin })
    observer.observe(element)
    return () => observer.disconnect()
  }, [available, enabled, rootMargin])

  useEffect(() => {
    if (!enabled || !available || !api || !visible) return
    const controller = new AbortController()
    let objectURL: string | null = null
    setLoading(true)
    setError(null)
    void api.getImage(`${basePath}/artifacts/${artifact.id}/content`, controller.signal, artifact.size_bytes).then(blob => {
      if (controller.signal.aborted) return
      objectURL = URL.createObjectURL(blob)
      setURL(objectURL)
    }).catch(cause => {
      if (controller.signal.aborted) return
      const missing = cause instanceof OperatorError && (cause.status === 404 || cause.status === 410)
      setError(external ? '上游图片暂时无法访问，链接可能已过期' : missing ? '文件已过期或不可用' : '图片读取失败')
    }).finally(() => {
      if (!controller.signal.aborted) setLoading(false)
    })
    return () => {
      controller.abort()
      if (objectURL) URL.revokeObjectURL(objectURL)
      setURL(null)
      setLoading(false)
    }
  }, [api, artifact.id, artifact.size_bytes, available, basePath, enabled, external, retry, visible])

  return { url, loading, error, available, external, frame, retry: () => setRetry(value => value + 1) }
}
