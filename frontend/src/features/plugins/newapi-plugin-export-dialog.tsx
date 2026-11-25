import { useState } from 'react'
import { Download } from 'lucide-react'
import { Button, Field, Modal, Switch, TextArea, TextInput } from '@/shared/ui'
import { generateNewApiPlugin, type NewApiProtocol } from './newapi-plugin-export'

const protocolOptions: { id: NewApiProtocol; label: string; detail: string }[] = [
  { id: 'openai-images', label: 'OpenAI Images', detail: '生成和编辑，沿用 OpenAI Images 请求格式。' },
  { id: 'm2a-openai-images', label: 'M2A OpenAI Images', detail: '与 OpenAI Images 共用路径，通过协议头选择 Media2API 格式。' },
  { id: 'gemini-images', label: 'Gemini Images', detail: '支持 v1、v1beta 的 generateContent 和 streamGenerateContent。' },
  { id: 'm2a-async', label: 'M2A Async Jobs', detail: 'New API 原生任务：提交、查询和 URL 图片结果。' },
]

export function NewApiPluginExportDialog({ onClose }: { onClose: () => void }) {
  const [protocols, setProtocols] = useState<NewApiProtocol[]>(protocolOptions.map(option => option.id))
  const [baseUrl, setBaseUrl] = useState(() => typeof window === 'undefined' ? '' : window.location.origin)
  const [models, setModels] = useState('media2api-async')
  const [error, setError] = useState('')
  const [status, setStatus] = useState('')
  const asyncEnabled = protocols.includes('m2a-async')

  function toggle(protocol: NewApiProtocol, checked: boolean) {
    setProtocols(current => checked ? [...new Set([...current, protocol])] : current.filter(item => item !== protocol))
    setError('')
    setStatus('')
  }

  function download() {
    setError('')
    setStatus('')
    try {
      const source = generateNewApiPlugin({ baseUrl, protocols, asyncModelIDs: models })
      const url = URL.createObjectURL(new Blob([source], { type: 'text/javascript;charset=utf-8' }))
      const link = document.createElement('a')
      link.href = url
      link.download = 'media2api-newapi-plugin.js'
      document.body.append(link)
      link.click()
      link.remove()
      window.setTimeout(() => URL.revokeObjectURL(url), 1000)
      setStatus('插件文件已下载。Client Key 需在 New API 渠道中单独填写。')
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : '生成插件失败，请检查设置后重试。')
    }
  }

  return <Modal open title="导出 New API 插件" description="生成可导入 New API 的插件文件。接入密钥不会写入文件。" width="640px" closeLabel="关闭 New API 插件导出" onClose={onClose} footer={<><Button variant="quiet" size="sm" onClick={onClose}>关闭</Button><Button variant="primary" size="sm" disabled={!protocols.length || !baseUrl.trim() || (asyncEnabled && !models.trim())} onClick={download}><Download size={14} />下载插件</Button></>}>
    <div className="m2-newapi-export">
      <section className="m2-newapi-export-protocols" aria-label="选择 New API 协议">
        <h3>接入协议</h3>
        {protocolOptions.map(option => <div className="m2-newapi-export-option" key={option.id}>
          <div><strong>{option.label}</strong><small>{option.detail}</small></div>
          <Switch label={option.label} checked={protocols.includes(option.id)} onChange={checked => toggle(option.id, checked)} />
        </div>)}
      </section>

      <Field label="Media2API 地址" required hint="填写 New API 服务能访问到的根地址；同一 Docker Compose 网络可用 http://media2api:8080。">
        <TextInput aria-label="Media2API 地址" value={baseUrl} onChange={event => { setBaseUrl(event.target.value); setError(''); setStatus('') }} placeholder="https://media2api.example.com" autoComplete="url" spellCheck={false} />
      </Field>

      {asyncEnabled && <Field label="异步模型名" required hint="New API 异步任务的模型名，可填 media2api-async；若它不是 Media2API 已发布模型名，需在 New API 渠道中映射到真实模型。多项用逗号或换行分隔。">
        <TextArea aria-label="异步模型名" rows={3} value={models} onChange={event => { setModels(event.target.value); setError(''); setStatus('') }} placeholder="media2api-async" spellCheck={false} />
      </Field>}

      {protocols.includes('m2a-openai-images') && <p className="m2-newapi-export-note">OpenAI Images 和 M2A OpenAI 共用请求路径。M2A 客户端需传 <code>X-Media2API-Protocol: MEDIA2API</code>；同一渠道还接标准 OpenAI 时，请在 New API 请求头覆盖中透传客户端请求头。</p>}
      {asyncEnabled && <p className="m2-newapi-export-note">异步结果使用 URL 交付；Base64 投影和远程取消暂不支持。Media2API 渠道若强制返回 Base64，异步取图会失败。</p>}
      {error && <p className="m2-newapi-export-message is-error" role="alert">{error}</p>}
      {status && <p className="m2-newapi-export-message" role="status">{status}</p>}
    </div>
  </Modal>
}
