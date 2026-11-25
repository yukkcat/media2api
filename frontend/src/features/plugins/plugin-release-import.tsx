import { useEffect, useRef, useState } from 'react'
import { useOperatorSession } from '@/app/session'
import { Button, Sheet, TextInput } from '@/shared/ui'
import { pluginErrorMessage, readProtocolPlugins } from './protocol-plugin-data'
import { readPluginRelease, type PluginReleasePreview } from './plugin-release-data'

export function PluginReleaseImport({ onClose, onImport }: { onClose: () => void; onImport: (release: PluginReleasePreview) => void }) {
  const { api } = useOperatorSession()
  const [url, setURL] = useState('')
  const [digest, setDigest] = useState('')
  const [preview, setPreview] = useState<PluginReleasePreview | null>(null)
  const [existing, setExisting] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])

  async function read() {
    if (!api || active.current) return
    const controller = new AbortController(); active.current = controller
    setBusy(true); setError(''); setPreview(null); setExisting(false)
    try {
      const expected = digest.trim()
      if (expected && !/^[a-f0-9]{64}$/.test(expected)) throw new Error('SHA256 需要 64 位小写十六进制字符。')
      const result = readPluginRelease(await api.post('/operator/v1/protocol-plugins/preview', { url: url.trim(), ...(expected ? { expected_sha256: expected } : {}) }, controller.signal))
      if (expected && result.sha256 !== expected) throw new Error('插件包 SHA256 不匹配，请重新读取。')
      const saved = readProtocolPlugins(await api.get('/operator/v1/protocol-plugins', controller.signal))
      if (!controller.signal.aborted) {
        setExisting(saved.some(item => item.id === result.plugin.id && item.version === result.plugin.version))
        setPreview(result)
      }
    } catch (cause) { if (!controller.signal.aborted) setError(pluginErrorMessage(cause, '读取插件包失败，请重试。')) }
    finally { if (active.current === controller) { active.current = null; setBusy(false) } }
  }

  return <Sheet open title="GitHub 导入" width="600px" closeLabel="关闭 GitHub 导入" onClose={onClose} busy={busy} footer={<><Button disabled={busy || !url.trim()} onClick={() => void read()}>{busy ? '正在校验…' : '读取并校验'}</Button><Button variant="primary" disabled={busy || !preview || existing} onClick={() => preview && onImport(preview)}>载入编辑器</Button></>}>
    <div className="m2-plugin-import">
      <label className="m2-plugin-control"><span>GitHub 文件地址</span><TextInput value={url} disabled={busy} onChange={event => { setURL(event.target.value); setPreview(null); setError('') }} placeholder="https://github.com/owner/repo/blob/main/plugin.json" autoComplete="off" /><small className="m2-muted">公开仓库的插件 JSON 文件，也支持 Raw 地址。</small></label>
      <label className="m2-plugin-control"><span>SHA256（可选）</span><TextInput value={digest} disabled={busy} onChange={event => { setDigest(event.target.value); setPreview(null); setError('') }} placeholder="核对发布者提供的文件摘要" autoComplete="off" spellCheck={false} /></label>
      {preview && <section className="m2-plugin-import-preview" aria-label="插件包预览">
        <strong>{preview.plugin.name} · {preview.plugin.version}</strong>
        <p>{preview.plugin.author} · {preview.plugin.id}</p>
        {preview.plugin.description && <p>{preview.plugin.description}</p>}
        <dl><dt>来源</dt><dd>{preview.source_url}</dd><dt>SHA256</dt><dd><code>{preview.sha256}</code></dd></dl>
        {existing && <p role="alert" className="m2-conversion-error">此版本已存在。更新插件时，请先修改 GitHub 文件中的版本号。</p>}
      </section>}
      <p className="m2-muted">协议包中的接口定义与文档会一起载入编辑器，保存草稿并发布后生效。执行器引用需与当前服务兼容；已有渠道继续使用原绑定版本。</p>
      {error && <p role="alert" className="m2-conversion-error">{error}</p>}
    </div>
  </Sheet>
}
