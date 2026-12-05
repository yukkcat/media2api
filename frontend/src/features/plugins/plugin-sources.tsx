import { useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowUpCircle, Download, ExternalLink, Plus, RefreshCw, Settings2 } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { requestOpenSystemUpdate } from '@/features/system-update/control'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { OverflowMenu } from '@/shared/components/resource-actions'
import { ResourceTableHeader } from '@/shared/components/resource-table'
import { DataTable } from '@/shared/components/structure'
import { Button, EmptyState, ErrorState, LoadingState, Select, Sheet, StatusBadge, TextInput } from '@/shared/ui'
import { DEFAULT_PLUGIN_SOURCE_URL, pluginSourcePath, readPluginSource, readPluginSources, type PluginSource } from './plugin-source-data'
import { partitionPluginSourceEntries, type PartitionedSourceEntry } from './plugin-version-status'
import { pluginErrorMessage, pluginExecutorUnavailableMessage, readProtocolPlugin, readProtocolPlugins, type PluginIdentity } from './protocol-plugin-data'
import './plugin-sources.css'

export function PluginSources({
  onClose,
  onManage,
  onChanged,
  activeCatalogVersions,
}: {
  onClose: () => void
  onManage: (identity: PluginIdentity) => void
  onChanged: () => void
  activeCatalogVersions?: ReadonlyMap<string, string>
}) {
  const { api, sessionId } = useOperatorSession()
  const queryClient = useQueryClient()
  const [url, setURL] = useState('')
  const [selected, setSelected] = useState('')
  const [busy, setBusy] = useState('')
  const [syncProgress, setSyncProgress] = useState('')
  const [error, setError] = useState('')
  const [upgradeRequired, setUpgradeRequired] = useState(false)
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
  const localReady = !!installed.data && !installed.error
  const partitioned = useMemo(
    () => (source && localReady) ? partitionPluginSourceEntries(source.entries, source.imports, installed.data, activeCatalogVersions) : { primary: [], historical: [], updatable: [] },
    [activeCatalogVersions, installed.data, localReady, source],
  )

  async function command(action: 'add' | 'check' | 'install', current?: PluginSource, identity?: PluginIdentity, sourceURL?: string) {
    if (!api || active.current) return
    if (action === 'add' && !canAdd) return
    const controller = new AbortController(); active.current = controller
    setBusy(identity ? identity.id + '@' + identity.version : action); setSyncProgress(''); setError(''); setUpgradeRequired(false); setNotice('')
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
        if (cause instanceof OperatorError && cause.code === 'plugin_executor_unavailable') setUpgradeRequired(true)
        setError(pluginErrorMessage(cause, '操作失败，请重新读取后重试。'))
        void queryClient.invalidateQueries({ queryKey })
        void queryClient.invalidateQueries({ queryKey: ['protocol-plugin-versions', sessionId] })
      }
    } finally { if (active.current === controller) { active.current = null; setBusy('') } }
  }

  async function syncAll(current: PluginSource, targets: PartitionedSourceEntry[]) {
    if (!api || active.current || !targets.length) return
    const controller = new AbortController(); active.current = controller
    setBusy('sync-all'); setError(''); setUpgradeRequired(false); setNotice('')
    let syncedCount = 0
    const executorBlocked: string[] = []
    let otherFailure = ''
    try {
      for (const [index, item] of targets.entries()) {
        if (controller.signal.aborted) return
        setSyncProgress(`${index + 1}/${targets.length}`)
        try {
          readProtocolPlugin(await api.post(pluginSourcePath(current.id) + '/install', {
            plugin_id: item.entry.id,
            version: item.entry.version,
            expected_source_version: operatorInt64(current.version),
          }, controller.signal), item.entry, true)
          syncedCount += 1
        } catch (cause) {
          if (controller.signal.aborted) return
          if (cause instanceof OperatorError && cause.code === 'plugin_executor_unavailable') {
            executorBlocked.push(`${item.entry.name} ${item.entry.version}`)
            continue
          }
          otherFailure = pluginErrorMessage(cause, '同步过程中断，请重新读取后重试。')
          break
        }
      }
      if (controller.signal.aborted) return
      await Promise.all([
        queryClient.invalidateQueries({ queryKey }),
        queryClient.invalidateQueries({ queryKey: ['protocol-plugin-versions', sessionId] }),
      ])
      if (controller.signal.aborted) return
      if (syncedCount > 0) onChanged()
      if (executorBlocked.length > 0) {
        setUpgradeRequired(true)
        const blockedList = executorBlocked.join('、')
        setError(syncedCount > 0
          ? `已同步 ${syncedCount} 个协议包；另有 ${executorBlocked.length} 个（${blockedList}）包含底层执行器更新，请先升级 Media2API 主程序（升级后会自动生效）。`
          : `所选协议包（${blockedList}）包含底层执行器更新，请先升级 Media2API 主程序（升级重启后会自动更新内置协议包）。`)
        if (otherFailure) setNotice(otherFailure)
      } else if (otherFailure) {
        if (syncedCount > 0) setNotice(`已完成 ${syncedCount} 个协议包同步。`)
        setError(otherFailure)
      } else {
        setNotice(`已一键更新 ${syncedCount} 个协议插件版本。已有渠道绑定保持不变。`)
      }
    } finally {
      if (active.current === controller) {
        active.current = null
        setBusy('')
        setSyncProgress('')
      }
    }
  }

  function checkUpdates() {
    if (sources.isPending || sources.isFetching || busy) return
    if (selected && source) { void command('check', source); return }
    const official = sources.data?.find(item => item.url === DEFAULT_PLUGIN_SOURCE_URL)
    if (official) { void command('check', official); return }
    void command('add', undefined, undefined, DEFAULT_PLUGIN_SOURCE_URL)
  }

  function renderTable(rows: PartitionedSourceEntry[]) {
    return <DataTable className="m2-plugin-source-table"><ResourceTableHeader cells={[{ key: 'plugin', label: '协议插件' }, { key: 'version', label: '版本' }, { key: 'status', label: '本地状态' }, { key: 'actions', ariaLabel: '操作' }]} /><tbody>{rows.map(({ entry, local, imported, activeLocalVersion, supersededBy }) => {
      const itemBusy = busy === entry.id + '@' + entry.version
      return <tr key={entry.id + '@' + entry.version}>
        <td><span className="m2-plugin-source-name">{entry.name}</span><small>{entry.id}</small>{entry.description && <small>{entry.description}</small>}</td>
        <td><code>{entry.version}</code><small title={entry.sha256}>SHA256 {entry.sha256.slice(0, 10)}…</small></td>
        <td>{local
          ? supersededBy
            ? <><span className="m2-plugin-source-superseded">历史版本</span><small>当前已启用 v{supersededBy}</small>{imported && <small>来自该 GitHub 仓库</small>}</>
            : <>{local.status === 'PUBLISHED' ? <span className="m2-plugin-source-installed">已安装</span> : <StatusBadge status={local.status} />}{local.executor_available === false && <small>{pluginExecutorUnavailableMessage}</small>}{imported && <small>来自该 GitHub 仓库</small>}</>
          : <><span className="m2-plugin-source-available">可同步</span>{activeLocalVersion && <small>当前 v{activeLocalVersion}</small>}</>}</td>
        <td className="m2-plugin-source-actions-cell"><div className="m2-plugin-source-row-actions">
          {!local && source && <Button size="sm" variant="quiet" disabled={!!busy} onClick={() => void command('install', source, entry)}>{itemBusy ? '同步中…' : '同步'}</Button>}
          <OverflowMenu
            label={entry.name}
            disabled={!!busy}
            modal
            actions={local
              ? [{ key: 'manage', label: '管理版本', icon: <Settings2 size={15} />, onSelect: () => onManage(entry) }]
              : [{ key: 'install', label: itemBusy ? '正在同步…' : '同步到本地', icon: <Download size={15} />, onSelect: () => source && void command('install', source, entry) }, { key: 'source', label: '打开 GitHub 文件', icon: <ExternalLink size={15} />, onSelect: () => window.open(entry.url, '_blank', 'noopener,noreferrer') }]}
          />
        </div></td>
      </tr>
    })}</tbody></DataTable>
  }

  return <Sheet open title="协议包更新" width="900px" closeLabel="关闭协议包更新" onClose={onClose} busy={!!busy} footer={<Button size="sm" disabled={!!busy} onClick={onClose}>关闭</Button>}>
    <div className="m2-plugin-source-manager">
      <div className="m2-plugin-source-intro">
        <p>从官方 GitHub 仓库检查协议包更新，支持一键将最新接口定义、模型目录和调用示例同步到本地。已有渠道绑定保持不变。</p>
        <small className="m2-muted">默认仅展示每个协议的最新版本；涉及底层 Go 执行器升级的版本随 Media2API 主程序更新自动生效。</small>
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
        {source && localReady && partitioned.updatable.length > 0 && <Button variant="primary" size="sm" disabled={!!busy || sources.isPending || sources.isFetching || !!sources.error || installed.isPending || installed.isFetching || !!installed.error} onClick={() => void syncAll(source, partitioned.updatable)}><Download size={14} />{busy === 'sync-all' ? `正在更新（${syncProgress}）…` : `一键更新全部（${partitioned.updatable.length}）`}</Button>}
        <Button size="sm" variant={source && partitioned.updatable.length > 0 ? 'secondary' : 'primary'} disabled={!!busy || sources.isPending || sources.isFetching || !!sources.error || (!canAdd && !source)} onClick={checkUpdates}><RefreshCw size={14} className={busy === 'check' || busy === 'add' ? 'm2-spin' : ''} />{busy === 'add' ? '正在检查…' : '检查更新'}</Button>
      </div>
      {notice && <p role="status" className="m2-plugin-source-notice">{notice}</p>}
      {error && <div role="alert" className="m2-conversion-error m2-plugin-source-alert"><span>{error}</span>{upgradeRequired && <Button size="sm" variant="secondary" onClick={() => { onClose(); requestOpenSystemUpdate() }}><ArrowUpCircle size={14} />打开版本与更新</Button>}</div>}
      {(sources.isPending || installed.isPending) ? <LoadingState label="读取本地协议插件版本…" /> : sources.error || installed.error ? <ErrorState message="读取协议包更新源或本地插件版本失败。" onRetry={() => { void sources.refetch(); void installed.refetch() }} /> : !source ? <EmptyState title="尚未检查官方协议包" description="点击“检查更新”读取官方 GitHub 索引；仓库中的新协议包版本会列在这里。" /> : <>
        <div className="m2-plugin-source-meta"><span>上次检查于 {new Date(source.checked_at).toLocaleString('zh-CN', { hour12: false })}</span><details><summary>仓库地址</summary><code>{source.url}</code></details></div>
        {partitioned.primary.length ? renderTable(partitioned.primary) : <EmptyState title="官方仓库暂未发布协议包" description="发布协议包并更新索引后，可在这里检查并同步到本地。" />}
        {partitioned.historical.length > 0 && <details className="m2-plugin-source-history">
          <summary>历史旧版本（{partitioned.historical.length}）</summary>
          {renderTable(partitioned.historical)}
        </details>}
      </>}
    </div>
  </Sheet>
}
