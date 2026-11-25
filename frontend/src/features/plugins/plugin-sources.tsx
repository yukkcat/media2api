import { useEffect, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, ExternalLink, Plus, RefreshCw, Settings2 } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { operatorInt64 } from '@/shared/api/transport'
import { OverflowMenu } from '@/shared/components/resource-actions'
import { ResourceTableHeader } from '@/shared/components/resource-table'
import { DataTable } from '@/shared/components/structure'
import { Button, EmptyState, ErrorState, LoadingState, Select, Sheet, StatusBadge, TextInput } from '@/shared/ui'
import { DEFAULT_PLUGIN_SOURCE_URL, pluginSourcePath, readPluginSource, readPluginSources, type PluginSource } from './plugin-source-data'
import { pluginErrorMessage, pluginExecutorUnavailableMessage, readProtocolPlugin, readProtocolPlugins, type PluginIdentity } from './protocol-plugin-data'
import './plugin-sources.css'

export function PluginSources({ onClose, onManage, onChanged }: { onClose: () => void; onManage: (identity: PluginIdentity) => void; onChanged: () => void }) {
  const { api, sessionId } = useOperatorSession()
  const queryClient = useQueryClient()
  const [url, setURL] = useState('')
  const [selected, setSelected] = useState('')
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  const queryKey = ['plugin-sources', sessionId] as const
  const sources = useQuery({ queryKey, enabled: !!api, retry: false, queryFn: async ({ signal }) => readPluginSources(await api!.get('/operator/v1/plugin-sources', signal)) })
  const installed = useQuery({ queryKey: ['protocol-plugin-versions', sessionId], enabled: !!api, retry: false, queryFn: async ({ signal }) => readProtocolPlugins(await api!.get('/operator/v1/protocol-plugins', signal)) })
  const source = sources.data?.find(item => item.id === selected)
    ?? sources.data?.find(item => item.url === DEFAULT_PLUGIN_SOURCE_URL)
    ?? sources.data?.[0]
  const canAdd = !!sources.data && !sources.isFetching && !sources.isError && sources.data.length < 32

  async function command(action: 'add' | 'check' | 'install', current?: PluginSource, identity?: PluginIdentity, sourceURL?: string) {
    if (!api || active.current) return
    if (action === 'add' && !canAdd) return
    const controller = new AbortController(); active.current = controller
    setBusy(identity ? identity.id + '@' + identity.version : action); setError(''); setNotice('')
    try {
      if (action === 'install') {
        if (!current || !identity) return
        const result = readProtocolPlugin(await api.post(pluginSourcePath(current.id) + '/install', { plugin_id: identity.id, version: identity.version, expected_source_version: operatorInt64(current.version) }, controller.signal), identity, true)
        if (!controller.signal.aborted) {
          await Promise.all([queryClient.invalidateQueries({ queryKey }), queryClient.invalidateQueries({ queryKey: ['protocol-plugin-versions', sessionId] })])
          if (controller.signal.aborted) return
          onChanged(); setNotice(result.name + ' ' + result.version + ' 已同步到本地协议插件。已有渠道绑定保持不变。')
        }
      } else {
        if (action === 'check' && !current) return
        const result = readPluginSource(await api.post(action === 'add' ? '/operator/v1/plugin-sources' : pluginSourcePath(current!.id) + '/check', action === 'add' ? { url: (sourceURL ?? url).trim() } : { expected_version: operatorInt64(current!.version) }, controller.signal), true)
        if (!controller.signal.aborted) {
          setSelected(result.id); if (action === 'add' && !sourceURL) setURL('')
          await queryClient.invalidateQueries({ queryKey })
          if (controller.signal.aborted) return
          setNotice(action === 'add' ? '官方协议包更新源已读取。可同步的版本已列出。' : '已检查协议包更新源，版本列表已更新。')
        }
      }
    } catch (cause) {
      if (!controller.signal.aborted) {
        setError(pluginErrorMessage(cause, '操作失败，请重新读取后重试。'))
        void queryClient.invalidateQueries({ queryKey })
        void queryClient.invalidateQueries({ queryKey: ['protocol-plugin-versions', sessionId] })
      }
    } finally { if (active.current === controller) { active.current = null; setBusy('') } }
  }

  function checkUpdates() {
    if (sources.isPending || sources.isFetching || busy) return
    if (selected && source) { void command('check', source); return }
    const official = sources.data?.find(item => item.url === DEFAULT_PLUGIN_SOURCE_URL)
    if (official) { void command('check', official); return }
    void command('add', undefined, undefined, DEFAULT_PLUGIN_SOURCE_URL)
  }

  return <Sheet open title="协议包更新" width="900px" closeLabel="关闭协议包更新" onClose={onClose} busy={!!busy} footer={<Button size="sm" disabled={!!busy} onClick={onClose}>关闭</Button>}>
    <div className="m2-plugin-source-manager">
      <div className="m2-plugin-source-intro">
        <p>从官方 GitHub 仓库检查协议包更新，将选定版本的接口定义和文档一起同步到本地。版本可以并存，已有渠道继续使用原绑定版本。</p>
        <small className="m2-muted">协议包支持受限 JSON 转换定义，或引用当前服务已安装的协议执行器。包内文档随版本更新；新增执行能力需要升级 Media2API。</small>
      </div>
      <details className="m2-plugin-source-advanced">
        <summary>添加其他 GitHub 仓库</summary>
        <form className="m2-plugin-source-add" onSubmit={event => { event.preventDefault(); void command('add') }}>
          <label className="m2-plugin-control"><span>GitHub 索引地址</span><TextInput aria-label="GitHub 索引地址" value={url} disabled={!!busy} onChange={event => setURL(event.target.value)} placeholder="https://raw.githubusercontent.com/owner/repo/main/plugins/index.json" autoComplete="off" /></label>
          <Button size="sm" type="submit" disabled={!!busy || !url.trim() || !canAdd}><Plus size={14} />{busy === 'add' ? '读取中…' : '添加仓库'}</Button>
        </form>
      </details>
      <div className="m2-plugin-source-toolbar">
        {(sources.data?.length ?? 0) > 1 ? <Select aria-label="协议包更新源" value={source?.id ?? ''} onValueChange={setSelected} disabled={!!busy} options={(sources.data ?? []).map(item => ({ value: item.id, label: item.url === DEFAULT_PLUGIN_SOURCE_URL ? 'Media2API 官方仓库' : item.name }))} /> : <strong className="m2-plugin-source-current">{source ? source.url === DEFAULT_PLUGIN_SOURCE_URL ? 'Media2API 官方仓库' : source.name : 'Media2API 官方仓库'}</strong>}
        <Button size="sm" disabled={!!busy || sources.isPending || sources.isFetching || !!sources.error || (!canAdd && !source)} onClick={checkUpdates}><RefreshCw size={14} className={busy === 'check' || busy === 'add' ? 'm2-spin' : ''} />{busy === 'add' ? '正在检查…' : '检查更新'}</Button>
      </div>
      {(sources.isPending || installed.isPending) ? <LoadingState label="读取本地协议插件版本…" /> : sources.error || installed.error ? <ErrorState message="读取协议包更新源或本地插件版本失败。" onRetry={() => { void sources.refetch(); void installed.refetch() }} /> : !source ? <EmptyState title="尚未检查官方协议包" description="点击“检查更新”读取官方 GitHub 索引；仓库中的新协议包版本会列在这里。" /> : <>
        <div className="m2-plugin-source-meta"><span>上次检查于 {new Date(source.checked_at).toLocaleString('zh-CN', { hour12: false })}</span><details><summary>仓库地址</summary><code>{source.url}</code></details></div>
        {source.entries.length ? <DataTable className="m2-plugin-source-table"><ResourceTableHeader cells={[{ key: 'plugin', label: '协议插件' }, { key: 'version', label: '版本' }, { key: 'status', label: '本地状态' }, { key: 'actions', ariaLabel: '操作' }]} /><tbody>{source.entries.map(entry => {
          const local = installed.data?.find(item => item.id === entry.id && item.version === entry.version)
          const imported = source.imports.find(item => item.plugin_id === entry.id && item.version === entry.version)
          return <tr key={entry.id + '@' + entry.version}>
            <td><span className="m2-plugin-source-name">{entry.name}</span><small>{entry.id}</small>{entry.description && <small>{entry.description}</small>}</td>
            <td><code>{entry.version}</code><small title={entry.sha256}>SHA256 {entry.sha256.slice(0, 10)}…</small></td>
            <td>{local ? <>{local.status === 'PUBLISHED' ? <span className="m2-plugin-source-installed">已安装</span> : <StatusBadge status={local.status} />}{local.executor_available === false && <small>{pluginExecutorUnavailableMessage}</small>}{imported && <small>来自该 GitHub 仓库</small>}</> : <span className="m2-plugin-source-available">可同步</span>}</td>
            <td className="m2-plugin-source-actions-cell"><OverflowMenu
              label={entry.name}
              disabled={!!busy}
              modal
              actions={local
                ? [{ key: 'manage', label: '管理版本', icon: <Settings2 size={15} />, onSelect: () => onManage(entry) }]
                : [{ key: 'install', label: busy === entry.id + '@' + entry.version ? '正在同步…' : '同步到本地', icon: <Download size={15} />, onSelect: () => void command('install', source, entry) }, { key: 'source', label: '打开 GitHub 文件', icon: <ExternalLink size={15} />, onSelect: () => window.open(entry.url, '_blank', 'noopener,noreferrer') }]}
            /></td>
          </tr>
        })}</tbody></DataTable> : <EmptyState title="官方仓库暂未发布协议包" description="发布协议包并更新索引后，可在这里检查并同步到本地。" />}
      </>}
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert" className="m2-conversion-error">{error}</p>}
    </div>
  </Sheet>
}
