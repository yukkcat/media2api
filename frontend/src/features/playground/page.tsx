import { useCallback, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { useQuery } from '@tanstack/react-query'
import { useSearchParams } from 'react-router-dom'
import { Code2, Eye, EyeOff, Info, LoaderCircle, Play, RotateCcw, Square, Trash2 } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { useClientProtocols, type ClientProtocolOption } from '@/shared/components/client-protocols'
import { ProtocolOptionIcon } from '@/shared/components/protocol-option-icon'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { HoverDetails } from '@/shared/components/hover-details'
import { ProtocolParameterControl } from '@/shared/components/protocol-parameter-control'
import { RefreshButton } from '@/shared/components/refresh-button'
import { Disclosure } from '@/shared/components/disclosure'
import { useToast } from '@/shared/components/toasts'
import { Button, Card, ConsolePage, ErrorState, Field, PageHeader, Select, TextArea, TextInput } from '@/shared/ui'
import { loadAllPages, useTestOptions } from './options'
import { isDocumentedCountField, supportsDocumentedCount, supportsDocumentedDelivery, supportsDocumentedNegativePrompt, testProtocols, type Delivery } from './protocols'
import { useTestRun, type RunSettings } from './use-test-run'
import { prepareSubmission } from './request'
import { RequestPreviewDialog, type RequestPreview } from './request-preview'
import { defaultControls, generationExample, parameterModel, exampleControls } from '@/shared/domain/plugin-documentation'
import { readClientKey, readList } from '@/shared/domain/client-keys'
import { useUsageDetail } from '@/shared/use-usage-detail'
import { TestRunResult } from './run-result'
import { requestHistoryKey } from './request-history'
import { playgroundDraftKey, readPlaygroundSelection, rememberPlaygroundSelection } from './draft'
import { usePlaygroundDraft } from './use-playground-draft'
import { channelProtocolName } from '@/shared/domain/channels'
import { protocolDisplayName } from '@/shared/domain/protocol-display'
import './page.css'

function record(value: unknown): Record<string, unknown> | null { return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : null }
export function PlaygroundPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  const [params] = useSearchParams()
  const clientKeyID = params.get('client_key_id') ?? readPlaygroundSelection(session.tenant?.id)
  return <TestRunPage key={`${session.sessionId}:${session.tenant?.id ?? ''}:${clientKeyID}`} clientKeyID={clientKeyID} onConnect={onConnect} />
}
function TestRunPage({ onConnect, clientKeyID }: { onConnect: () => void; clientKeyID: string }) {
  const session = useOperatorSession()
  const [params, setParams] = useSearchParams()
  const { draft, updateDraft, updateProtocolField, clearDraft, resetVersion, storageFailed } = usePlaygroundDraft(playgroundDraftKey(session.tenant?.id, clientKeyID), params, session.connected)
  const { protocol, model, channelID, prompt, negativePrompt, count, delivery, lookupID } = draft
  const syncSelectionParams = useCallback((values: Partial<Record<'protocol' | 'model' | 'channel_id', string>>) => {
    const next = new URLSearchParams(params)
    if (clientKeyID) next.set('client_key_id', clientKeyID)
    for (const [key, value] of Object.entries(values)) {
      if (value) next.set(key, value)
      else next.delete(key)
    }
    if (next.toString() !== params.toString()) setParams(next, { replace: true })
  }, [params, setParams, clientKeyID])
  const options = useTestOptions()
  const protocols = useClientProtocols()
  const run = useTestRun(requestHistoryKey(session.tenant?.id, clientKeyID))
  const [requestPreviewOpen, setRequestPreviewOpen] = useState(false)
  // Runtime details are evidence for the request viewer. Keep the query lazy so
  // completing a test run does not issue a hidden detail request before the
  // operator opens "查看请求".
  const runtimeEnabled = session.connected && !!session.api && !!session.tenant && !!run.jobID && (!!run.error || requestPreviewOpen)
  const runtimeLog = useUsageDetail(run.jobID, { enabled: runtimeEnabled, open: requestPreviewOpen, running: run.busy, intervalMs: 2_000 })
  const wasRunning = useRef(run.busy)
  const refetchRuntime = runtimeLog.refetch
  useEffect(() => {
    if (wasRunning.current && !run.busy && runtimeEnabled) void refetchRuntime()
    wasRunning.current = run.busy
  }, [run.busy, runtimeEnabled, refetchRuntime])
  const failedAttempt = runtimeLog.data?.attempts.at(-1)
  const notify = useToast()
  const [clientKey, setClientKey] = useState('')
  const [visibleKey, setVisibleKey] = useState(false)
  const [customTemplate, setCustomTemplate] = useState<Record<string, unknown> | undefined>()
  const [customTemplateLoading, setCustomTemplateLoading] = useState(false)
  const [customTemplateError, setCustomTemplateError] = useState('')
  const [error, setError] = useState('')
  const channels = options.data?.channels.filter(item => item.status === 'ACTIVE') ?? []
  const clientKeysQuery = useQuery({
    queryKey: ['playground-client-keys', session.sessionId, session.tenant?.id],
    enabled: session.connected && !!session.api && !!session.tenant,
    retry: false,
    staleTime: 30_000,
    queryFn: ({ signal }) => {
      const id = session.tenant!.id
      const base = `/operator/v1/tenants/${encodeURIComponent(id)}/client-keys`
      return loadAllPages(cursor => {
        const query = new URLSearchParams({ limit: '100' })
        if (cursor) query.set('after', cursor)
        return session.api!.get<unknown>(`${base}?${query}`, signal).then(value => readList(value, item => readClientKey(item, id)))
      })
    },
  })
  const activeClientKeys = useMemo(() => clientKeysQuery.data?.filter(item => item.status === 'ACTIVE') ?? [], [clientKeysQuery.data])
  const selectedClientKey = activeClientKeys.find(item => item.id === clientKeyID)
  useEffect(() => {
    if (selectedClientKey) rememberPlaygroundSelection(session.tenant?.id, selectedClientKey.id)
  }, [selectedClientKey, session.tenant?.id])
  const clientKeySecretQuery = useQuery({
    queryKey: ['playground-client-key-secret', session.sessionId, session.tenant?.id, selectedClientKey?.id],
    enabled: session.connected && !!session.api && !!session.tenant && !!selectedClientKey,
    retry: false,
    staleTime: Infinity,
    gcTime: 0,
    queryFn: async ({ signal }) => {
      const value = record(await session.api!.get<unknown>(`/operator/v1/tenants/${encodeURIComponent(session.tenant!.id)}/client-keys/${encodeURIComponent(selectedClientKey!.id)}/secret`, signal))
      if (typeof value?.client_key !== 'string' || !value.client_key) throw new Error('无法读取此接入 Key。')
      return value.client_key
    },
  })
  const clientKeyLoading = session.connected && (clientKeysQuery.isPending || (!!selectedClientKey && clientKeySecretQuery.isPending))
  const clientKeyError = clientKeysQuery.error instanceof Error
    ? clientKeysQuery.error.message
    : clientKeyID && !clientKeysQuery.isPending && !selectedClientKey
      ? '此接入 Key 不存在或已停用。'
      : clientKeySecretQuery.error instanceof Error ? clientKeySecretQuery.error.message : ''
  const apiKeyValue = session.connected ? clientKeySecretQuery.data ?? '' : clientKey
  const clientKeyPolicy = useMemo(() => selectedClientKey ? {
    protocol_mode: selectedClientKey.protocol_mode,
    allowed_protocols: selectedClientKey.allowed_protocols ?? [],
    allowed_models: selectedClientKey.allowed_models,
  } : null, [selectedClientKey])
  const protocolOptions = useMemo<ClientProtocolOption[]>(() => {
    if (!session.connected) return testProtocols.map(item => ({ id: item.value, label: item.label, category: 'platform' as const, capabilities: ['image.generate'], pluginID: item.value.toLowerCase(), pluginVersion: 'builtin' }))
    return protocols.options
  }, [protocols.options, session.connected])
  const permittedProtocolOptions = useMemo(() => {
    if (session.connected && !selectedClientKey) return []
    if (!clientKeyPolicy || clientKeyPolicy.protocol_mode === 'ALL') return protocolOptions
    return protocolOptions.filter(item => clientKeyPolicy.allowed_protocols.includes(item.id))
  }, [clientKeyPolicy, protocolOptions, selectedClientKey, session.connected])
  const selectedProtocol = permittedProtocolOptions.find(item => item.id === protocol)
  const documentation = selectedProtocol?.plugin?.manifest.documentation
  const savedProtocolFields = draft.fieldsByScope[JSON.stringify([protocol, model])] ?? {}
  const documentationModel = parameterModel(documentation, model, savedProtocolFields.parameter_model)
  const protocolFields = { ...(documentationModel ? defaultControls(documentationModel) : {}), ...savedProtocolFields }
  const selectedFormat = (protocolFields.format ?? protocolFields.output_format ?? '').trim().toLowerCase()
  const documentationExample = generationExample(documentation)
  const documentationControls = documentationExample && documentationModel
    ? exampleControls(documentationExample, documentationModel).filter(control => !isDocumentedCountField(control.id) && ((control.id !== 'frame_count' && control.id !== 'frame_duration_ms') || selectedFormat === 'gif'))
    : []
  const customRequest = record(customTemplate?.request)
  const documentedBody = documentationExample?.request.body
  const documentedPayload = documentedBody?.kind === 'json' ? documentedBody.payload : documentedBody?.kind === 'multipart' ? documentedBody.fields : undefined
  const supportsCount = documentation
    ? supportsDocumentedCount(documentedPayload)
    : protocol.startsWith('CUSTOM_CLIENT:')
      ? typeof customRequest?.count_path === 'string'
      : ['UNIFIED_ASYNC', 'OPENAI', 'MEDIA2API'].includes(protocol)
  const supportsDelivery = documentation
    ? supportsDocumentedDelivery(documentedPayload)
    : protocol.startsWith('CUSTOM_CLIENT:')
      ? typeof customRequest?.delivery_path === 'string'
      : ['UNIFIED_ASYNC', 'OPENAI', 'MEDIA2API'].includes(protocol)
  const supportsNegativePrompt = protocol.startsWith('CUSTOM_CLIENT:')
    ? typeof customRequest?.negative_prompt_path === 'string'
    : ['UNIFIED_ASYNC', 'MEDIA2API'].includes(protocol) || supportsDocumentedNegativePrompt(documentedPayload)
  const customFields = useMemo(() => {
    const fields: { id: string; label: string; placeholder: string }[] = []
    if (!customRequest) return fields
    if (typeof customRequest.size_path === 'string' || typeof customRequest.width_path === 'string' || typeof customRequest.height_path === 'string') fields.push({ id: 'size', label: '输出尺寸', placeholder: '例如 1536x1024' })
    if (typeof customRequest.aspect_ratio_path === 'string') fields.push({ id: 'ratio', label: '宽高比', placeholder: '例如 3:2' })
    if (typeof customRequest.quality_path === 'string') fields.push({ id: 'quality', label: '质量', placeholder: '按协议填写' })
    if (typeof customRequest.provider_options_path === 'string') fields.push({ id: 'provider_options', label: '供应商扩展参数', placeholder: '{"key":"value"}' })
    return fields
  }, [customRequest])
  useEffect(() => {
    let live = true
    const revision = selectedProtocol?.runtimeRevision
    if (!session.connected || !protocol.startsWith('CUSTOM_CLIENT:') || !revision || !session.api) {
      setCustomTemplate(undefined); setCustomTemplateError(''); setCustomTemplateLoading(false)
      return () => { live = false }
    }
    setCustomTemplateLoading(true); setCustomTemplateError('')
    void session.api.get<unknown>(`/operator/v1/protocol-templates/client/${encodeURIComponent(revision)}`).then(value => {
      if (!live) return
      const root = record(value); const definition = record(root?.definition) ?? root
      if (!definition || !record(definition.request)) throw new Error('自定义协议定义不完整。')
      setCustomTemplate(definition); setCustomTemplateLoading(false)
    }).catch(error => {
      if (!live) return
      setCustomTemplate(undefined); setCustomTemplateLoading(false); setCustomTemplateError(error instanceof Error ? error.message : '读取自定义协议定义失败。')
    })
    return () => { live = false }
  }, [protocol, selectedProtocol?.runtimeRevision, session.connected, session.api])
  useEffect(() => {
    if (!protocols.complete || !clientKeyPolicy || !permittedProtocolOptions.length) return
    if (!permittedProtocolOptions.some(item => item.id === protocol)) {
      const fallback = permittedProtocolOptions[0].id
      updateDraft({ protocol: fallback, model: '', channelID: '' })
      syncSelectionParams({ protocol: fallback, model: '', channel_id: '' })
    }
  }, [clientKeyPolicy, permittedProtocolOptions, protocol, protocols.complete, syncSelectionParams, updateDraft])
  const allowedPublicModels = useMemo(() => clientKeyPolicy ? new Set(clientKeyPolicy.allowed_models) : null, [clientKeyPolicy])
  const eligibleModels = (options.data?.models ?? []).filter(entry => entry.model.status === 'ACTIVE' && (!allowedPublicModels || allowedPublicModels.has(entry.model.public_id)) && entry.revision?.capabilities.media_kind === 'image' && entry.revision.capabilities.operations.includes('generate') && !!selectedProtocol && selectedProtocol.capabilities.includes('image.generate') && entry.routes.some(route => route.status === 'ACTIVE' && channels.some(channel => channel.id === route.channel_id)))
  // Model selection resets a pinned channel to automatic routing. Keeping the
  // full authorized model list here avoids a dead-end where a model from
  // another channel cannot be reached because the current channel filters it
  // out before the operator can change the model.
  const availableModels = eligibleModels
  const selectedModel = eligibleModels.find(entry => entry.model.public_id === model)
  // Keep every active channel visible so the operator can understand the
  // available pool. A channel without a route for the selected model remains
  // disabled in the menu instead of disappearing and looking like it was
  // never configured.
  const eligibleChannelIDs = new Set(eligibleModels.flatMap(entry => entry.routes
    .filter(route => route.status === 'ACTIVE' && channels.some(channel => channel.id === route.channel_id))
    .map(route => route.channel_id)))
  const availableChannels = channels.filter(channel => eligibleChannelIDs.has(channel.id))
  const selectedChannel = availableChannels.find(item => item.id === channelID)
  const selectedChannelHasRoute = !selectedModel || !channelID || selectedModel.routes.some(route => route.status === 'ACTIVE' && route.channel_id === channelID)
  const maxCount = protocol === 'GEMINI' || selectedFormat === 'svg' ? 1 : Math.min(16, selectedModel?.revision?.capabilities.max_outputs ?? 16)
  useEffect(() => {
    if (!clientKeyPolicy || !options.data || !protocols.complete || !selectedProtocol) return
    if (eligibleModels.length && !selectedModel) {
      const fallback = eligibleModels[0].model.public_id
      updateDraft({ model: fallback, channelID: '' })
      syncSelectionParams({ model: fallback, channel_id: '' })
    } else if (channelID && (!selectedChannel || !selectedChannelHasRoute)) {
      updateDraft({ channelID: '' })
      syncSelectionParams({ channel_id: '' })
    }
  }, [channelID, clientKeyPolicy, eligibleModels, options.data, protocols.complete, selectedChannel, selectedChannelHasRoute, selectedModel, selectedProtocol, syncSelectionParams, updateDraft])
  const effectiveDelivery = protocol === 'GEMINI' ? 'base64' : delivery === 'metadata' && protocol !== 'UNIFIED_ASYNC' ? 'url' : delivery
  function chooseProtocol(value: string) {
    updateDraft({ protocol: value }); setError('')
    syncSelectionParams({ protocol: value })
  }
  function chooseClientKey(value: string) {
    rememberPlaygroundSelection(session.tenant?.id, value)
    const next = new URLSearchParams(params)
    if (value) next.set('client_key_id', value)
    else next.delete('client_key_id')
    next.delete('protocol'); next.delete('model'); next.delete('channel_id')
    setParams(next, { replace: true })
  }
  function clearInputs() {
    clearDraft(); setClientKey(''); setVisibleKey(false); setError(''); setRequestPreviewOpen(false)
    const next = new URLSearchParams(params)
    if (clientKeyID) next.set('client_key_id', clientKeyID)
    next.delete('protocol'); next.delete('model'); next.delete('channel_id')
    setParams(next, { replace: true })
  }
  function settings(): RunSettings {
    if (!apiKeyValue.trim()) throw new Error(session.connected ? '请选择可用的接入 Key。' : '请输入 API Key 明文。')
    if (channelID && (!selectedChannel || !selectedChannelHasRoute)) throw new Error('所选渠道没有当前模型的有效路由，请切换模型或选择自动路由。')
    if (session.connected && !protocols.complete) throw new Error('请先完成协议列表加载。')
    if (!protocolOptions.some(item => item.id === protocol)) throw new Error('请选择可用的下游调用格式。')
    return { endpoint: window.location.origin.replace(/\/+$/, ''), key: apiKeyValue.trim(), clientKeyID: selectedClientKey?.id, channelID, protocol, protocolLabel: selectedProtocol?.label ?? protocolDisplayName(protocol), model: model.trim(), prompt: prompt.trim(), negativePrompt: supportsNegativePrompt ? negativePrompt : '', count: supportsCount ? Number(count) : 1, delivery: effectiveDelivery, modelCapabilities: selectedModel?.revision?.capabilities, protocolFields: { ...savedProtocolFields, count: supportsCount ? count : '1' }, protocolContext: { documentation, customTemplate, ...(selectedProtocol?.runtimeRevision ? { customTemplateRevision: selectedProtocol.runtimeRevision } : {}) } }
  }
  function submissionSettings(): RunSettings {
    const value = settings()
    if (customTemplateLoading) throw new Error('正在加载协议参数，请稍后重试。')
    if (customTemplateError) throw new Error(customTemplateError)
    if (!value.model || !value.prompt) throw new Error('请选择模型并填写提示词。')
    if (session.connected && (!selectedClientKey || !selectedModel || options.error)) throw new Error('请为此接入 Key 选择已授权的模型和调用格式。')
    if (!Number.isSafeInteger(value.count) || value.count < 1 || value.count > maxCount) throw new Error(`图片数量应为 1 到 ${maxCount}。`)
    return value
  }
  let preview: RequestPreview | null = null
  let previewError = ''
  if (requestPreviewOpen && run.events.length) {
    preview = { request: run.request, events: run.events, protocol: run.protocol ?? protocol, protocolLabel: run.protocolLabel || protocolDisplayName(run.protocol || protocol), providerProtocol: runtimeLog.data?.job.upstream_protocol, providerChannelLabel: runtimeLog.data?.job.channel_name }
  } else if (requestPreviewOpen) {
    try {
      const value = submissionSettings()
      preview = { request: prepareSubmission(value).snapshot, protocol, protocolLabel: selectedProtocol?.label ?? protocolDisplayName(protocol), providerProtocol: selectedChannel?.protocol, providerChannelLabel: selectedChannel?.name ? `${channelProtocolName(selectedChannel)} · ${selectedChannel.name}` : undefined }
    } catch (cause) { previewError = cause instanceof Error ? cause.message : '请检查请求设置。' }
  }
  async function refreshRun() {
    if (!apiKeyValue.trim()) { setError('请先选择可用的接入 Key。'); return }
    await run.refresh({ endpoint: window.location.origin, key: apiKeyValue.trim(), clientKeyID: selectedClientKey?.id })
  }
  async function submit(event: FormEvent) {
    event.preventDefault(); if (run.busy) return; setError('')
    try {
      await run.submit(submissionSettings())
    } catch (cause) { setError(cause instanceof Error ? cause.message : '请检查请求设置。') }
  }
  async function lookup(event: FormEvent) {
    event.preventDefault(); if (run.busy) return; setError('')
    try { await run.lookup(settings(), lookupID.trim()) } catch (cause) { setError(cause instanceof Error ? cause.message : '查询失败。') }
  }
  async function copy(value: string) { try { await navigator.clipboard.writeText(value); notify({ message: '已复制', tone: 'success' }) } catch { setError('复制失败，请手动选择并复制。') } }
  const busy = run.busy || run.restoring
  const requestUnavailable = session.connected && (!options.data || !protocols.complete || !selectedClientKey || !apiKeyValue || clientKeySecretQuery.isPending || !!clientKeySecretQuery.error)
  return <ConsolePage className="m2-playground-page" layout="viewport">
    <PageHeader title="测试运行" actions={<><RefreshButton refreshing={options.isFetching || protocols.isFetching || clientKeysQuery.isFetching || clientKeySecretQuery.isFetching} disabled={busy || !session.connected} onClick={() => { void options.refetch(); void protocols.refetch(); void clientKeysQuery.refetch(); if (selectedClientKey) void clientKeySecretQuery.refetch() }} /><Button variant="secondary" size="sm" disabled={busy} onClick={() => { run.reset(); setError('') }}><RotateCcw size={14} />新建测试</Button></>} />
    <div className="m2-playground-stage">
      <Card as="div" className="m2-playground-workspace">
      <section className="m2-playground-panel m2-playground-request" aria-label="请求设置">
        <header className="m2-playground-panel-heading"><h2>请求设置</h2><Button type="button" variant="quiet" size="sm" disabled={busy} onClick={clearInputs}><Trash2 size={14} />清空输入</Button>{!session.connected && <Button variant="quiet" size="sm" onClick={onConnect}>连接管理服务</Button>}</header>
        <form onSubmit={submit} className="m2-playground-form">
          <div className="m2-playground-form-body">
          {session.connected && <Field label="接入 Key" required><Select aria-label="接入 Key" value={selectedClientKey?.id ?? ''} placeholder={clientKeysQuery.isPending ? '正在读取接入 Key…' : '选择接入 Key'} disabled={busy || clientKeysQuery.isPending || !!clientKeysQuery.error} onValueChange={chooseClientKey} options={activeClientKeys.map(item => ({ value: item.id, label: item.key_prefix }))} /></Field>}
          <Field label="API Key" required><div className="m2-test-key-input"><TextInput aria-label="API Key" type={visibleKey ? 'text' : 'password'} autoComplete="off" spellCheck={false} value={apiKeyValue} onChange={event => setClientKey(event.target.value)} readOnly={session.connected} disabled={busy || clientKeyLoading || (session.connected && !selectedClientKey)} placeholder={clientKeyLoading ? '正在读取接入 Key…' : session.connected ? '选择接入 Key 后自动填入' : '输入完整 API Key'} /><Button type="button" size="icon" variant="quiet" aria-label={visibleKey ? '隐藏 Key' : '显示 Key'} onClick={() => setVisibleKey(!visibleKey)} disabled={!apiKeyValue}>{visibleKey ? <EyeOff size={15} /> : <Eye size={15} />}</Button></div></Field>
          <div className="m2-playground-fields">
          <Field label="客户端协议"><Select aria-label="客户端协议" value={permittedProtocolOptions.some(item => item.id === protocol) ? protocol : ''} placeholder={selectedClientKey ? '选择调用格式' : '先选择接入 Key'} disabled={busy || (session.connected && (!selectedClientKey || !protocols.complete))} onValueChange={chooseProtocol} options={permittedProtocolOptions.map(item => ({ value: item.id, label: item.label, icon: <ProtocolOptionIcon option={item} /> }))} /></Field>
          <Field label="模型" required>{session.connected ? <Select aria-label="模型" value={selectedModel ? model : ''} placeholder={selectedClientKey ? '选择已授权模型' : '先选择接入 Key'} disabled={busy || !selectedClientKey || !options.data || !protocol} onValueChange={value => { updateDraft({ model: value, channelID: '' }); syncSelectionParams({ model: value, channel_id: '' }); setError('') }} options={availableModels.map(entry => ({ value: entry.model.public_id, label: entry.model.public_id }))} /> : <TextInput aria-label="模型 ID" value={model} onChange={event => { updateDraft({ model: event.target.value }); syncSelectionParams({ model: event.target.value }) }} disabled={busy} placeholder="输入对外模型 ID" />}</Field>
          </div>
          <div className="m2-playground-upstream-field">
          <Field label="上游渠道" hint="当前模型无路由的渠道不可选。"><Select aria-label="上游渠道" value={channelID || 'auto'} disabled={busy || !options.data || !model} onValueChange={value => { const nextChannelID = value === 'auto' ? '' : value; updateDraft({ channelID: nextChannelID }); syncSelectionParams({ channel_id: nextChannelID }); setError('') }} options={[{ value: 'auto', label: '自动路由' }, ...availableChannels.map(item => ({ value: item.id, label: `${item.name} · ${channelProtocolName(item)}${selectedModel && !selectedModel.routes.some(route => route.status === 'ACTIVE' && route.channel_id === item.id) ? '（当前模型无路由）' : ''}`, icon: <ProtocolIcon protocol={item.protocol} size={16} />, disabled: !!selectedModel && !selectedModel.routes.some(route => route.status === 'ACTIVE' && route.channel_id === item.id) }))]} /></Field>
          <HoverDetails label="协议转换说明" className="m2-playground-upstream-help" trigger={<Info size={14} aria-hidden="true" />}><p>客户端协议和上游渠道协议可以不同，Media2API 会自动转换请求与响应。</p></HoverDetails>
          </div>
          {(options.error || protocols.error || customTemplateError || clientKeyError) && <ErrorState compact message={clientKeyError || customTemplateError || '配置未完整加载，请刷新后重试。'} />}
          {!!documentation?.models.length && !documentation.models.some(item => item.id === model) && <Field label="参数参考模型"><Select aria-label="参数参考模型" value={documentationModel?.id ?? ''} placeholder="选择参数对应的模型" disabled={busy} onValueChange={value => updateProtocolField('parameter_model', value)} options={documentation.models.map(item => ({ value: item.id, label: item.label }))} /><small>用于选择尺寸等参数规则；实际请求仍使用上面的公共模型。</small></Field>}
          <Field label="提示词" required><TextArea aria-label="提示词" value={prompt} onChange={event => updateDraft({ prompt: event.target.value })} disabled={busy} placeholder="描述你想生成的图片…" /></Field>
          {(documentationControls.length > 0 || customFields.length > 0 || supportsCount || supportsDelivery || supportsNegativePrompt) && <div className="m2-protocol-fields" role="group" aria-label="协议参数">
            <strong className="m2-protocol-fields-title">协议参数</strong>
            {documentationControls.map(control => <ProtocolParameterControl key={`${protocol}:${model}:${documentationModel?.id}:${resetVersion}:${control.id}`} control={control} values={protocolFields} disabled={busy} onChange={value => { updateProtocolField(control.id, value); if ((control.id === 'format' || control.id === 'output_format') && value.trim().toLowerCase() === 'svg' && Number(count) > 1) updateDraft({ count: '1' }) }} />)}
            {customFields.map(field => <Field key={field.id} label={field.label}><TextInput aria-label={field.label} value={protocolFields[field.id] ?? ''} onChange={event => updateProtocolField(field.id, event.target.value)} disabled={busy || customTemplateLoading} placeholder={field.placeholder} /></Field>)}
            {supportsCount && <Field label="图片数量（n）" hint={selectedFormat === 'svg' ? 'SVG 矢量图仅支持单张输出（n=1）。' : undefined}><TextInput aria-label="图片数量" type="number" min="1" max={maxCount} value={selectedFormat === 'svg' ? '1' : count} onChange={event => updateDraft({ count: event.target.value })} disabled={busy || selectedFormat === 'svg'} /></Field>}
            {supportsDelivery && <Field label="返回格式"><Select aria-label="返回格式" value={effectiveDelivery} disabled={busy} onValueChange={value => updateDraft({ delivery: value as Delivery })} options={[{ value: 'url', label: 'url（平台图片链接）' }, { value: 'base64', label: 'b64_json（Base64 图片数据）' }, ...(protocol === 'UNIFIED_ASYNC' ? [{ value: 'metadata', label: '任务记录' }] : [])]} /></Field>}
            {supportsNegativePrompt && <div className="m2-protocol-fields-wide"><Field label="负面提示词"><TextArea aria-label="负面提示词" value={negativePrompt} onChange={event => updateDraft({ negativePrompt: event.target.value })} disabled={busy} placeholder="描述希望避免的内容（可选）" /></Field></div>}
          </div>}
          {storageFailed && <ErrorState compact message="浏览器未能保存输入，请检查本地存储空间或浏览器设置。" />}
          {error && <ErrorState compact message={error} />}
          </div>
          <div className="m2-form-actions m2-playground-actions"><Button type="button" variant="secondary" size="sm" disabled={run.restoring} onClick={() => setRequestPreviewOpen(true)}><Code2 size={14} />查看请求</Button><Button type="submit" variant="primary" size="sm" disabled={busy || requestUnavailable || customTemplateLoading}>{busy ? <LoaderCircle size={14} className="m2-spin" /> : <Play size={14} />}{busy ? '执行中' : '开始运行'}</Button>{run.canCancel && <Button type="button" variant="secondary" size="sm" onClick={() => void run.cancel()}><Square size={13} />取消任务</Button>}</div>
        </form>
      </section>
      <TestRunResult run={run} protocolLabel={run.protocolLabel || protocolOptions.find(item => item.id === run.protocol)?.label || protocolDisplayName(run.protocol || '')} onCopy={copy} onClear={() => { run.clearHistory(); setRequestPreviewOpen(false) }} onRefresh={() => void refreshRun()} canRefresh={!!apiKeyValue} diagnostic={run.error && run.jobID && session.connected ? { pending: runtimeLog.isPending, error: !!runtimeLog.error, attempt: failedAttempt } : undefined} outputArtifacts={runtimeLog.data?.artifacts}>
        {(protocol === 'UNIFIED_ASYNC' || protocol === 'MEDIA2API') && <Disclosure title="查询已有任务"><form className="m2-test-job-query" onSubmit={lookup}><TextInput aria-label="查询任务 ID" placeholder="job_…" value={lookupID} onChange={event => updateDraft({ lookupID: event.target.value })} disabled={busy} /><Button type="submit" variant="secondary" size="sm" disabled={busy || !lookupID.trim()}>查询</Button></form></Disclosure>}
      </TestRunResult>
      </Card>
    </div>
    {requestPreviewOpen && <RequestPreviewDialog preview={preview} error={previewError} busy={run.busy} runtime={{ detail: runtimeLog.data, pending: runtimeEnabled && runtimeLog.isPending, refreshing: runtimeLog.isFetching, canRefresh: runtimeEnabled, error: runtimeEnabled && runtimeLog.error ? '读取服务端记录失败，已保存的请求和响应仍可查看。' : undefined, onRetry: () => void runtimeLog.refetch() }} onClose={() => setRequestPreviewOpen(false)} />}
  </ConsolePage>
}
