import { useCallback, useEffect, useRef, useState } from 'react'
import { useOperatorSession } from '@/app/session'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { Button, ConfirmDialog, ErrorState, LoadingState, Segmented, Select, Sheet, StatusBadge, TextArea, TextInput } from '@/shared/ui'
import { ExampleCode } from './doc-primitives'
import type { PluginReleaseInput } from './plugin-release-data'
import { parsePluginDefinition, parsePluginDocumentation, pluginDocumentationFields, readPluginDefinitions, pluginErrorMessage, pluginExecutorUnavailableMessage, pluginJSON, protocolPluginPath, readProtocolPlugin, readProtocolPlugins, starterClient, starterProvider, validPluginIdentity, type PluginIdentity, type PluginDocumentationField, type ProtocolPluginRecord } from './protocol-plugin-data'

type Draft = { id: string; name: string; author: string; version: string; description: string; client: string; provider: string; documentation: string; client_documentation: string; provider_documentation: string }
const initialDraft: Draft = { id: '', name: '', author: '', version: '1.0.0', description: '', client: pluginJSON(starterClient), provider: pluginJSON(starterProvider), documentation: '', client_documentation: '', provider_documentation: '' }
const draftFrom = (item: PluginReleaseInput): Draft => ({ id: item.id, name: item.name, author: item.author, version: item.version, description: item.description, client: pluginJSON(item.client_definition), provider: pluginJSON(item.provider_definition), documentation: item.documentation ? pluginJSON(item.documentation) : '', client_documentation: item.client_documentation ? pluginJSON(item.client_documentation) : '', provider_documentation: item.provider_documentation ? pluginJSON(item.provider_documentation) : '' })

export function ProtocolPluginEditor({ identity, imported, onClose, onChanged }: { identity?: PluginIdentity; imported?: PluginReleaseInput; onClose: () => void; onChanged: () => void }) {
  const { api } = useOperatorSession()
  const [record, setRecord] = useState<ProtocolPluginRecord | null>(null)
  const [identityLocked, setIdentityLocked] = useState(!!identity)
  const [draft, setDraft] = useState<Draft>(() => imported ? draftFrom(imported) : initialDraft)
  const [saved, setSaved] = useState<Draft>(initialDraft)
  const [target, setTarget] = useState(identity)
  const [loading, setLoading] = useState(!!identity)
  const [loadFailed, setLoadFailed] = useState(false)
  const [busy, setBusy] = useState(false)
  const [uncertain, setUncertain] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const [section, setSection] = useState('client')
  const [documentationType, setDocumentationType] = useState<PluginDocumentationField>('documentation')
  const [retiring, setRetiring] = useState(false)
  const [copying, setCopying] = useState(false)
  const [nextVersion, setNextVersion] = useState('')
  const [copyError, setCopyError] = useState('')
  const active = useRef<AbortController | null>(null)
  const frozen = record?.status === 'PUBLISHED' || record?.status === 'RETIRED'
  const usesInstalledExecutor = !!record?.client_definition.executor
  const retirementDescription = usesInstalledExecutor
    ? '停用后不再允许新渠道绑定此版本；不会卸载已部署的执行器或关闭协议标准接口。已有渠道和已接受任务继续使用原绑定。'
    : '停用后不再接受该版本的新渠道绑定和接口调用；已接受的任务继续执行。'
  const dirty = !frozen && JSON.stringify(draft) !== JSON.stringify(saved)
  const disabled = busy || uncertain || loadFailed

  const accept = useCallback((item: ProtocolPluginRecord) => {
    const value = draftFrom(item)
    setRecord(item); setIdentityLocked(true); setDraft(value); setSaved(value); setTarget({ id: item.id, version: item.version })
  }, [])
  useEffect(() => {
    if (!identity || !api) return
    const controller = new AbortController(); active.current = controller
    void api.get('/operator/v1/protocol-plugins', controller.signal).then(value => {
      const item = readProtocolPlugins(value).find(item => item.id === identity.id && item.version === identity.version)
      if (!item) throw new Error('此插件版本不存在，请刷新插件列表。')
      if (!controller.signal.aborted) accept(item)
    }).catch(cause => { if (!controller.signal.aborted) { setLoadFailed(true); setError(cause instanceof Error ? cause.message : '读取插件失败。') } })
      .finally(() => { if (active.current === controller) { active.current = null; setLoading(false) } })
    return () => controller.abort()
  }, [api, identity, accept])
  useEffect(() => () => active.current?.abort(), [])

  function change<K extends keyof Draft>(key: K, value: Draft[K]) { setDraft(previous => ({ ...previous, [key]: value })); setNotice(''); setError('') }

  async function command(action: 'save' | 'publish' | 'retire' | 'refresh') {
    if (!api || active.current || busy) return
    const controller = new AbortController(); active.current = controller
    setBusy(true); setError(''); setNotice(''); setRetiring(false)
    try {
      if (action === 'refresh') {
        if (!target) throw new Error('请先保存插件草稿。')
        const item = readProtocolPlugins(await api.get('/operator/v1/protocol-plugins', controller.signal)).find(item => item.id === target.id && item.version === target.version)
        if (!controller.signal.aborted) {
          if (item) accept(item)
          else if (uncertain && !record) setTarget(undefined)
          else throw new Error('此版本不存在，请刷新插件列表。')
          setLoadFailed(false); setUncertain(false); setNotice(item ? '已重新读取服务器版本。' : '服务器尚未保存此版本，可以重新保存。'); onChanged()
        }
        return
      }
      if (disabled) throw new Error('请先重新读取此版本，再进行修改。')
      let item: ProtocolPluginRecord
      if (action === 'save') {
        if (!validPluginIdentity(draft.id, draft.version)) throw new Error('插件 ID 使用小写字母、数字或 . _ -；版本使用精确版本号，例如 1.0.0。')
        if (!draft.name.trim() || !draft.author.trim()) throw new Error('请填写插件名称和作者。')
        const id = { id: draft.id, version: draft.version }
        const definitions = readPluginDefinitions(parsePluginDefinition(draft.client), parsePluginDefinition(draft.provider))
        const documentation = Object.fromEntries(pluginDocumentationFields.flatMap(field => draft[field].trim() ? [[field, parsePluginDocumentation(draft[field])]] : []))
        const body = { name: draft.name.trim(), author: draft.author.trim(), description: draft.description.trim(), ...documentation, client_definition: definitions.client, provider_definition: definitions.provider, expected_version: operatorInt64(record?.draft_version ?? 0) }
        setTarget(id)
        item = readProtocolPlugin(await api.put(protocolPluginPath(id), body, controller.signal), id, true)
        if (item.status !== 'DRAFT') throw new OperatorError(200, 'invalid_response', '保存结果需要核实，请重新读取此版本。', null, null, true)
      } else {
        if (!record || dirty || (action === 'publish' ? record.status !== 'DRAFT' : record.status !== 'PUBLISHED')) throw new Error('请先保存草稿，再发布当前版本。')
        item = readProtocolPlugin(await api.post(`${protocolPluginPath(record)}/${action}`, { expected_version: operatorInt64(record.draft_version) }, controller.signal), record, true)
        if (item.status !== (action === 'publish' ? 'PUBLISHED' : 'RETIRED')) throw new OperatorError(200, 'invalid_response', '操作结果需要核实，请重新读取此版本。', null, null, true)
      }
      if (!controller.signal.aborted) {
        accept(item); onChanged()
        setNotice(action === 'save' ? '草稿已保存。' : action === 'publish' ? '此版本已发布，可用于渠道和接口调用。' : item.client_definition.executor ? '此协议包版本已停用；已部署的执行器和协议标准接口保持原状态。' : '此版本已停用；已有任务保留原版本。')
        if (action === 'publish') setSection('usage')
      }
    } catch (cause) {
      if (!controller.signal.aborted) {
        setError(pluginErrorMessage(cause, '插件操作失败。'))
        if (cause instanceof OperatorError && (cause.outcomeUnknown || (cause.status === 409 && cause.code !== 'plugin_executor_unavailable'))) setUncertain(true)
      }
    } finally { if (active.current === controller) { active.current = null; setBusy(false) } }
  }

  function copyVersion() {
    if (!record || !validPluginIdentity(record.id, nextVersion) || nextVersion === record.version) { setCopyError('请输入不同的精确版本号，例如 1.1.0。'); return }
    const value = { ...draft, version: nextVersion }
    setRecord(null); setTarget(undefined); setDraft(value); setSaved({ ...value, version: '' }); setCopying(false); setUncertain(false); setError(''); setNotice('填写新版本后保存草稿，已有绑定继续使用原版本。'); setSection('client')
  }

  const footer = <div className="m2-protocol-editor-actions">
    <div>{!frozen && <Button variant="primary" disabled={disabled || loading} onClick={() => void command('save')}>{busy ? '处理中…' : '保存草稿'}</Button>}{record?.status === 'DRAFT' && <Button disabled={disabled || dirty || record.executor_available === false} onClick={() => void command('publish')}>发布版本</Button>}</div>
    <div>{record && <Button variant="quiet" disabled={disabled} onClick={() => { setNextVersion(''); setCopyError(''); setCopying(true) }}>另存新版本</Button>}{record?.status === 'PUBLISHED' && <Button variant="quiet" disabled={disabled} onClick={() => setRetiring(true)}>停用版本</Button>}{target && <Button variant="quiet" disabled={busy || loading || (dirty && !uncertain)} onClick={() => void command('refresh')}>重新读取</Button>}</div>
  </div>
  return <Sheet open title={record ? `${record.name} · ${record.version}` : identityLocked ? '新版本草稿' : '新增插件'} width="920px" closeLabel="关闭插件编辑" onClose={onClose} busy={busy} dirty={dirty && !loading && !loadFailed} footer={footer}>
    <div className="m2-protocol-editor">
      {loading ? <LoadingState label="正在读取插件…" /> : loadFailed ? <ErrorState message="此版本读取失败，请重新读取后再编辑。" onRetry={() => void command('refresh')} /> : <>
        <div className="m2-template-status">{record ? <StatusBadge status={record.status} /> : <span>未保存</span>}{dirty && <span>有未保存修改</span>}</div>
        {record?.executor_available === false && <p className="m2-support-note" role="status">{pluginExecutorUnavailableMessage}</p>}
        <div className="m2-protocol-identity">
          <label className="m2-plugin-control"><span>插件名称</span><TextInput value={draft.name} onChange={event => change('name', event.target.value)} readOnly={identityLocked} disabled={disabled} placeholder="我的图片协议" /></label>
          <label className="m2-plugin-control"><span>插件 ID</span><TextInput value={draft.id} onChange={event => change('id', event.target.value)} readOnly={identityLocked} disabled={disabled} placeholder="my-images" autoComplete="off" /></label>
          <label className="m2-plugin-control"><span>作者</span><TextInput value={draft.author} onChange={event => change('author', event.target.value)} readOnly={identityLocked} disabled={disabled} placeholder="作者或团队" /></label>
          <label className="m2-plugin-control"><span>版本</span><TextInput value={draft.version} onChange={event => change('version', event.target.value)} readOnly={!!record} disabled={disabled} placeholder="1.0.0" autoComplete="off" /></label>
        </div>
        <label className="m2-plugin-control"><span>描述</span><TextInput value={draft.description} onChange={event => change('description', event.target.value)} readOnly={frozen} disabled={disabled} placeholder="可选" /></label>
        <Segmented value={section} onChange={setSection} ariaLabel="插件编辑内容" options={[{ value: 'client', label: '请求接口' }, { value: 'provider', label: '渠道接口' }, { value: 'documentation', label: '插件资料' }, { value: 'usage', label: '使用方式' }]} />
        {section === 'client' || section === 'provider' ? <label className="m2-plugin-control m2-protocol-definition"><span>{section === 'client' ? '请求解析与结果返回' : '上游请求与结果解析'}</span><TextArea rows={22} spellCheck={false} value={section === 'client' ? draft.client : draft.provider} readOnly={frozen} disabled={disabled} onChange={event => change(section === 'client' ? 'client' : 'provider', event.target.value)} /><small className="m2-muted">两个定义属于同一个协议版本，共同保存、发布和停用。可同时使用受限 JSON 转换定义，或引用服务端已安装的精确执行器版本。</small></label>
          : section === 'documentation' ? <div className="m2-plugin-doc-body"><label className="m2-plugin-control"><span>资料类型</span><Select aria-label="资料类型" value={documentationType} onValueChange={value => setDocumentationType(value as PluginDocumentationField)} disabled={disabled} options={[{ value: 'documentation', label: '公共资料' }, { value: 'client_documentation', label: '平台调用文档' }, { value: 'provider_documentation', label: '上游接口文档' }]} /></label><label className="m2-plugin-control m2-protocol-definition"><span>模型目录、概览、接口文档和调用示例</span><TextArea rows={22} spellCheck={false} aria-label="模型目录、概览、接口文档和调用示例" value={draft[documentationType]} readOnly={frozen} disabled={disabled} onChange={event => change(documentationType, event.target.value)} placeholder={'{\n  "schema_version": "v1",\n  "summary": "...",\n  "audience": "...",\n  "overview": [],\n  "models": [],\n  "operations": [],\n  "examples": []\n}'} /><small className="m2-muted">资料与接口定义一起纳入远程协议包和精确版本。平台或上游文档留空时使用公共资料；三份都留空时不附带文档。</small></label></div>
          : <section className="m2-template-usage" aria-label="插件使用方式">
          <p>发布后，在渠道的插件下拉框中选择此插件和版本。调用端使用接入 Key，请求中的 model 对应平台公开模型名。</p>
          {record?.status === 'PUBLISHED' && (record.client_definition.executor ? <p className="m2-support-note">此协议包使用服务端已安装的执行器，沿用协议标准调用地址；具体入口和请求格式见平台调用文档。</p> : <ExampleCode title="请求入口" value={`POST /v1/custom/${record.runtime_revision}/jobs\nAuthorization: Bearer <接入 Key>\nContent-Type: application/json`} />)}
          <p className="m2-support-note">发布新版本不会替换已有渠道绑定。{retirementDescription}</p>
        </section>}
      </>}
      {uncertain && <p className="m2-support-note" role="status">写入结果需要核实。重新读取后才能继续操作；如需保留本地修改，请先复制 JSON。</p>}
      {error && <p role="alert" className="m2-conversion-error">{error}</p>}
      {notice && <p role="status">{notice}</p>}
    </div>
    <ConfirmDialog open={retiring} title="停用此插件版本？" description={retirementDescription} confirmLabel="停用版本" danger onClose={() => setRetiring(false)} onConfirm={() => void command('retire')} />
    <ConfirmDialog open={copying} title="另存新版本" confirmLabel="创建草稿" onClose={() => setCopying(false)} onConfirm={copyVersion}><label className="m2-plugin-control"><span>新版本号</span><TextInput aria-label="新版本号" value={nextVersion} placeholder="1.1.0" onChange={event => { setNextVersion(event.target.value); setCopyError('') }} /></label>{copyError && <p role="alert" className="m2-conversion-error">{copyError}</p>}</ConfirmDialog>
  </Sheet>
}
