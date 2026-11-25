import { useEffect, useRef, useState } from 'react'
import { ArrowRight, ArrowUpRight, Check, CircleAlert, Play } from 'lucide-react'
import { useClientProtocols } from '@/shared/components/client-protocols'
import { ProtocolParameterControl } from '@/shared/components/protocol-parameter-control'
import { defaultControls, exampleControls, generationExample, parameterModel } from '@/shared/domain/plugin-documentation'
import { useOperatorSession } from '@/app/session'
import { DetailWorkspace, type DetailWorkspaceHandle } from '@/shared/components/detail-workspace'
import { Disclosure } from '@/shared/components/disclosure'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { Button, Segmented, Select, TextArea, TextInput } from '@/shared/components/primitives'
import { Modal } from '@/shared/components/structure'
import { ExampleCode } from './doc-primitives'
import { conversionNodes, ProtocolConversionFlow, type ConversionNodeId, type NodeState } from '@/shared/components/protocol-conversion-flow'
import { parsePreviewDocument, previewJSON, previewModel, previewNotes, previewProtocols, previewRequest, previewResponse, previewStages, previewTemplate, readImageConversionPreview, requestModelHint, stabilityOperations, type ImageConversionPreviewResult, type PreviewDirection, type PreviewOperation, type PreviewProtocol, type StabilityOperation } from './image-conversion-preview-data'
import './image-conversion-preview.css'

type DirectionPreview = { result: ImageConversionPreviewResult | null; error: string; running: boolean }
const emptyPreview = (): DirectionPreview => ({ result: null, error: '', running: false })
const directions: PreviewDirection[] = ['request', 'response']
const directionNodes: Record<PreviewDirection, ConversionNodeId[]> = {
  request: ['client_request', 'image_request', 'provider_request'],
  response: ['provider_response', 'image_result', 'client_response'],
}

function failedNode(direction: PreviewDirection, preview: DirectionPreview): ConversionNodeId | undefined {
  if (preview.error || preview.result?.issue?.stage === 'input') return directionNodes[direction][0]
  const stage = preview.result?.issue?.stage
  if (!stage) return undefined
  return directionNodes[direction][stage === 'encode' || stage === 'response_encode' ? 2 : 1]
}

function previewNodeStates(previews: Record<PreviewDirection, DirectionPreview>): Partial<Record<ConversionNodeId, NodeState>> {
  const states: Partial<Record<ConversionNodeId, NodeState>> = { client_request: 'input', provider_response: 'input' }
  for (const direction of directions) {
    const preview = previews[direction]
    const [, intermediate, target] = directionNodes[direction]
    const result = preview.result
    states[intermediate] = result?.[direction === 'request' ? 'image_request' : 'image_result'] ? 'ready' : preview.running ? 'pending' : 'idle'
    states[target] = result?.[direction === 'request' ? 'provider_request' : 'client_response'] ? 'ready' : preview.running ? 'pending' : 'idle'
    const failure = failedNode(direction, preview)
    if (failure) states[failure] = 'error'
  }
  return states
}

export function ImageConversionPreviewDialog({ onClose }: { onClose: () => void }) {
  const { sessionId } = useOperatorSession()
  return <Modal open title="图片协议转换预览" width="1200px" onClose={onClose} closeLabel="关闭转换预览" className="m2-detail-workspace-dialog m2-image-preview-dialog">
    <ImageConversionPreview key={sessionId} />
  </Modal>
}

export function ImageConversionPreview() {
  const { api } = useOperatorSession()
  const catalog = useClientProtocols()
  const [parameters, setParameters] = useState<Record<string, Record<string, string>>>({})
  const protocolOptions = previewProtocols.map(option => ({ ...option, icon: <ProtocolIcon protocol={option.value} size={21} /> }))
  const [client, setClient] = useState<PreviewProtocol>('OPENAI')
  const [provider, setProvider] = useState<PreviewProtocol>('GEMINI')
  const [operation, setOperation] = useState<PreviewOperation>('generate')
  const [publicModel, setPublicModel] = useState('image-demo')
  const [upstreamModel, setUpstreamModel] = useState(previewModel('GEMINI', 'generate'))
  const [stabilityOperation, setStabilityOperation] = useState<StabilityOperation>('generate/core')
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const [responses, setResponses] = useState<Record<string, string>>({})
  const [templates, setTemplates] = useState<Record<string, string>>({})
  const [selected, setSelected] = useState<ConversionNodeId>('client_request')
  const [previews, setPreviews] = useState<Record<PreviewDirection, DirectionPreview>>({ request: emptyPreview(), response: emptyPreview() })
  const active = useRef<Record<PreviewDirection, AbortController | null>>({ request: null, response: null })
  const revisions = useRef<Record<PreviewDirection, number>>({ request: 0, response: 0 })
  const workspace = useRef<DetailWorkspaceHandle>(null)
  const selectionRevision = useRef(0)
  const requestKey = `${client}:${operation}`
  const documentation = catalog.options.find(item => item.id === client)?.plugin?.manifest.documentation
  const savedFields = parameters[client] ?? {}
  const selectedModel = parameterModel(documentation, publicModel, savedFields.parameter_model)
  const fields = { ...defaultControls(selectedModel), ...savedFields }
  const example = generationExample(documentation)
  const controls = example && selectedModel ? exampleControls(example, selectedModel).filter(control => control.id !== 'count') : []
  function requestExample() { return previewRequest(client, operation, publicModel, stabilityOperation, documentation, fields) }
  let defaultRequest = '', requestError = ''
  try { defaultRequest = requestExample() } catch (error) { requestError = error instanceof Error ? error.message : '参数无效' }
  const request = drafts[requestKey] ?? defaultRequest
  function changeParameter(id: string, value: string) {
    invalidate(['request'])
    setParameters(current => ({ ...current, [client]: { ...current[client], [id]: value } }))
    setDrafts(current => { const next = { ...current }; delete next[requestKey]; return next })
  }
  const response = responses[provider] ?? previewResponse(provider)
  const clientTemplate = templates[`client:${operation}`] ?? previewTemplate('client', operation)
  const providerTemplate = templates[`provider:${operation}`] ?? previewTemplate('provider', operation)
  const selectedNode = conversionNodes[selected]
  const selectedPreview = previews[selectedNode.direction]
  const input = selected === 'client_request' || selected === 'provider_response'
  const running = directions.some(direction => previews[direction].running)
  const selectedDocument = input ? null : selectedPreview.result?.[selected]
  const clientLabel = previewProtocols.find(option => option.value === client)!.label
  const providerLabel = previewProtocols.find(option => option.value === provider)!.label
  useEffect(() => {
    const controllers = active.current
    return () => { for (const direction of directions) controllers[direction]?.abort() }
  }, [api])

  function invalidate(affected: PreviewDirection[] = directions) {
    for (const direction of affected) {
      revisions.current[direction] += 1
      active.current[direction]?.abort()
      active.current[direction] = null
    }
    setPreviews(current => {
      const next = { ...current }
      for (const direction of affected) next[direction] = emptyPreview()
      return next
    })
  }

  function cancel() {
    for (const direction of directions) {
      revisions.current[direction] += 1
      active.current[direction]?.abort()
      active.current[direction] = null
    }
    setPreviews(current => ({ request: { ...current.request, running: false }, response: { ...current.response, running: false } }))
  }

  function selectStabilityOperation(value: string) {
    const next = value.startsWith('generate/') ? 'generate' : 'edit'
    invalidate()
    setStabilityOperation(value as StabilityOperation)
    setOperation(next)
    setDrafts(current => { const result = { ...current }; if (value === 'generate/core') delete result['STABILITY_IMAGES:generate']; else result['STABILITY_IMAGES:' + next] = previewRequest('STABILITY_IMAGES', next, publicModel, value as StabilityOperation); return result })
    if (provider === 'STABILITY_IMAGES') setUpstreamModel(value)
  }

  async function runDirection(direction: PreviewDirection): Promise<DirectionPreview | null> {
    if (!api) return null
    const controller = new AbortController()
    active.current[direction] = controller
    setPreviews(current => ({ ...current, [direction]: { ...emptyPreview(), running: true } }))
    let next = emptyPreview()
    try {
      const requestMode = direction === 'request'
      if (!publicModel.trim() || !upstreamModel.trim()) throw new Error('请填写公共模型与上游模型。')
      const body = {
        direction, client_protocol: client, provider_protocol: provider, public_model: publicModel.trim(), upstream_model: upstreamModel.trim(),
        ...(requestMode ? { request: parsePreviewDocument(request, '下游请求 JSON') } : { provider_response: parsePreviewDocument(response, '上游响应 JSON') }),
        ...(requestMode && client === 'STABILITY_IMAGES' ? { client_operation: stabilityOperation } : {}),
        ...(client === 'CUSTOM' ? { client_template: parsePreviewDocument(clientTemplate, '下游映射模板') } : {}),
        ...(provider === 'CUSTOM' ? { provider_template: parsePreviewDocument(providerTemplate, '上游映射模板') } : {}),
      }
      next = { ...next, result: readImageConversionPreview(await api.post('/operator/v1/image-conversions/preview', body, controller.signal), direction) }
    } catch (cause) {
      next = { ...next, error: cause instanceof Error ? cause.message : '转换预览失败，请重试。' }
    }
    if (controller.signal.aborted || active.current[direction] !== controller) return null
    active.current[direction] = null
    setPreviews(current => ({ ...current, [direction]: next }))
    return next
  }

  async function run() {
    if (!api || directions.some(direction => active.current[direction])) return
    const selection = selected
    const direction = conversionNodes[selection].direction
    const revision = revisions.current[direction]
    const selectedRevision = selectionRevision.current
    const [outgoing, incoming] = await Promise.all([runDirection('request'), runDirection('response')])
    const result = direction === 'request' ? outgoing : incoming
    if (result && revisions.current[direction] === revision && selectionRevision.current === selectedRevision && (selection === 'client_request' || selection === 'provider_response')) {
      setSelected(failedNode(direction, result) ?? directionNodes[direction][2])
      workspace.current?.showContent()
    }
  }

  function selectNode(node: ConversionNodeId) {
    selectionRevision.current += 1
    setSelected(node)
    workspace.current?.showContent()
  }

  function editDocument(value: string) {
    invalidate([selectedNode.direction])
    if (selected === 'client_request') setDrafts(current => ({ ...current, [requestKey]: value }))
    else setResponses(current => ({ ...current, [provider]: value }))
  }

  function loadExample() {
    if (selected === 'client_request') editDocument(defaultRequest)
    else editDocument(previewResponse(provider))
  }

  return <section className="m2-image-preview" aria-label="图片转换预览">
    <div className="m2-image-preview-controls">
      <div className="m2-image-preview-intro"><p>一次调用，去程转换请求，回程转换响应。</p><span>离线预览</span></div>
      <div className="m2-image-preview-configuration">
        <div className="m2-image-preview-route" aria-label="当前转换配置"><strong><span aria-hidden="true"><ProtocolIcon protocol={client} size={16} /></span>{clientLabel}</strong><ArrowRight size={13} aria-hidden="true" /><strong><span aria-hidden="true"><ProtocolIcon protocol={provider} size={16} /></span>{providerLabel}</strong><span>{publicModel || '未填写公共模型'}</span></div>
        <Disclosure title="协议与模型配置">
          <div className="m2-image-preview-fields" aria-label="共用协议与模型配置">
            <label className="m2-plugin-control"><span>下游协议 · 调用方使用</span><Select aria-label="下游协议" value={client} options={protocolOptions} onValueChange={value => { const next = value as PreviewProtocol; setClient(next); if (next === 'STABILITY_IMAGES') selectStabilityOperation(operation === 'edit' ? 'edit/inpaint' : 'generate/core'); else invalidate() }} /></label>
            <label className="m2-plugin-control"><span>上游协议 · 渠道使用</span><Select aria-label="上游协议" value={provider} options={protocolOptions} onValueChange={value => { const next = value as PreviewProtocol; invalidate(); setProvider(next); setUpstreamModel(previewModel(next, operation)) }} /></label>
            <label className="m2-plugin-control"><span>公共模型 · 调用方填写</span><TextInput aria-label="公共模型" value={publicModel} maxLength={256} required onChange={event => { invalidate(); setPublicModel(event.target.value) }} /><small>{requestModelHint(client)}</small></label>
            <label className="m2-plugin-control"><span>上游模型 · 渠道映射</span><TextInput aria-label="上游模型" value={upstreamModel} maxLength={256} required onChange={event => { invalidate(); setUpstreamModel(event.target.value) }} /><small>用于上游请求编码，不校验真实模型是否可用。</small></label>
          </div>
          {operation === 'generate' && documentation && <div className="m2-image-preview-fields" aria-label="生成参数">
            {!documentation.models.some(item => item.id === publicModel) && documentation.models.length > 0 && <label className="m2-plugin-control"><span>参数参考模型</span><Select aria-label="参数参考模型" value={selectedModel?.id ?? ''} placeholder="选择参数对应的模型" options={documentation.models.map(item => ({ value: item.id, label: item.label }))} onValueChange={value => changeParameter('parameter_model', value)} /></label>}
            {controls.map(control => <ProtocolParameterControl key={client + ':' + selectedModel?.id + ':' + control.id} control={control} values={fields} onChange={value => changeParameter(control.id, value)} />)}
          </div>}
          <div className="m2-image-preview-scenario">
            <Segmented size="sm" ariaLabel="预览场景" value={operation} options={[{ value: 'generate', label: '文本生图' }, { value: 'edit', label: '参考图编辑' }]} onChange={value => { const next = value as PreviewOperation; if (client === 'STABILITY_IMAGES') selectStabilityOperation(next === 'edit' ? 'edit/inpaint' : 'generate/core'); else { invalidate(); setOperation(next) } }} />
            {client === 'STABILITY_IMAGES' && <Select aria-label="Stability 请求操作" value={stabilityOperation} options={stabilityOperations.map(value => ({ value, label: value }))} onValueChange={selectStabilityOperation} />}
          </div>
        </Disclosure>
      </div>
      <div className="m2-image-preview-actions"><Button type="button" variant="primary" size="sm" disabled={running || !api || !request.trim()} onClick={() => void run()}><Play size={14} aria-hidden="true" />{running ? '正在预览…' : '预览请求与返回'}</Button>{running && <Button type="button" size="sm" onClick={cancel}>取消预览</Button>}<span className="m2-image-preview-note">使用响应样例，不请求真实渠道。</span></div>
      {requestError && drafts[requestKey] === undefined && <p className="m2-image-preview-note" role="status">{requestError}</p>}
      <div className="m2-image-preview-outcomes" aria-label="请求与返回预览结果">
        {directions.map(direction => <PreviewOutcome key={direction} direction={direction} preview={previews[direction]} onShowFailure={() => selectNode(failedNode(direction, previews[direction])!)} />)}
      </div>
    </div>
    <DetailWorkspace ref={workspace} label="协议转换工作台" navigationLabel="协议转换导航" contentLabel={selectedNode.title + '内容'} contentTitle={selectedNode.title} selectedKey={selected} navigation={({ contentId }) => <ProtocolConversionFlow compact clientLabel={clientLabel} providerLabel={providerLabel} clientIcon={<ProtocolIcon protocol={client} size={20} />} providerIcon={<ProtocolIcon protocol={provider} size={20} />} selected={selected} onSelect={selectNode} viewerId={contentId} states={previewNodeStates(previews)} />}>
      <div className="m2-image-preview-viewer">
        <div className="m2-image-preview-viewer-heading"><p>{selectedNode.description}</p>{input && <Button type="button" variant="quiet" size="sm" onClick={loadExample}>{selected === 'client_request' ? '载入请求示例' : '载入响应示例'}</Button>}</div>
        {(selectedPreview.error || selectedPreview.result?.issue) && <p className="m2-image-preview-error-detail">{selectedPreview.error || selectedPreview.result?.issue?.message}</p>}
        {input ? <>
          <PreviewDocumentEditor label={selected === 'client_request' ? '下游请求 JSON' : '上游响应 JSON'} value={selected === 'client_request' ? request : response} onChange={editDocument} />
          {selected === 'client_request' ? previewNotes(client, provider, operation).map(note => <p key={note} className="m2-image-preview-note">{note}</p>) : <p className="m2-image-preview-note">这是可编辑的上游响应样例，不是本次请求的真实生成结果。仅支持非流式完成响应和内置图片样例。</p>}
        </> : selectedDocument ? <ExampleCode title={selectedNode.title} value={previewJSON(selectedDocument)} /> : <div className="m2-image-preview-empty"><p>{selectedPreview.running ? '正在转换，请稍候…' : failedNode(selectedNode.direction, selectedPreview) ? '这一步尚未生成内容，请查看失败原因。' : '运行预览后，在这里查看转换内容。'}</p></div>}
        {selectedNode.direction === 'request' && previews.request.result && <PreviewRequestDetails result={previews.request.result} />}
        {(client === 'CUSTOM' || provider === 'CUSTOM') && <Disclosure title="自定义映射模板"><div className="m2-image-preview-templates">
          {client === 'CUSTOM' && <PreviewDocumentEditor label="下游映射模板" value={clientTemplate} onChange={value => { invalidate(); setTemplates(current => ({ ...current, ['client:' + operation]: value })) }} note="同一份模板负责解析下游请求和渲染下游响应。" />}
          {provider === 'CUSTOM' && <PreviewDocumentEditor label="上游映射模板" value={providerTemplate} onChange={value => { invalidate(); setTemplates(current => ({ ...current, ['provider:' + operation]: value })) }} note="同一份模板负责编码上游请求和解析上游响应。" />}
        </div></Disclosure>}
      </div>
    </DetailWorkspace>
  </section>
}

function PreviewOutcome({ direction, preview, onShowFailure }: { direction: PreviewDirection; preview: DirectionPreview; onShowFailure: () => void }) {
  const label = direction === 'request' ? '请求' : '返回'
  const issue = preview.result?.issue
  const failed = !!preview.error || !!issue
  const message = preview.running ? `${label}转换中…` : failed ? `${label}转换未通过 · ${issue ? previewStages[issue.stage] : '输入或连接检查'}` : preview.result?.compatible ? `${label}转换通过` : `${label}待预览`
  const detail = preview.error || issue?.message || (preview.running ? '正在检查格式转换' : preview.result ? '选择左侧节点查看结果' : '编辑输入后运行预览')
  return <div className="m2-image-preview-outcome" data-failed={failed || undefined}>
    <div className="m2-image-preview-outcome-heading"><p className="m2-image-preview-status" role="status" title={message}>{failed ? <CircleAlert size={14} aria-hidden="true" /> : preview.result?.compatible ? <Check size={14} aria-hidden="true" /> : null}<span>{message}</span></p>{failed && <Button type="button" variant="quiet" size="icon" aria-label={'查看' + label + '失败步骤'} onClick={onShowFailure}><ArrowUpRight size={14} aria-hidden="true" /></Button>}</div>
    <p className={failed ? 'm2-image-preview-error' : 'm2-image-preview-note'} role={failed ? 'alert' : undefined} title={detail}>{detail}</p>
  </div>
}

function PreviewRequestDetails({ result }: { result: ImageConversionPreviewResult }) {
  if (!result.omitted_fields?.length && !result.original_image_request && !result.rule_changes?.length) return null
  return <Disclosure title="请求转换说明">
    {!!result.omitted_fields?.length && <section className="m2-image-preview-warnings" aria-label="已省略参数"><h3>已省略参数</h3><p>目标协议无法表达以下参数，其余内容已继续转换。</p><ul>{result.omitted_fields.map((field, index) => <li key={`${field.path}:${index}`}><code>{field.path}</code><span>{field.reason}</span></li>)}</ul></section>}
    {result.original_image_request && <ExampleCode title="规则处理前的中间态" value={previewJSON(result.original_image_request)} />}
    {!!result.rule_changes?.length && <ExampleCode title="规则修改记录" value={previewJSON(result.rule_changes)} />}
  </Disclosure>
}

function PreviewDocumentEditor({ label, value, onChange, note }: { label: string; value: string; onChange: (value: string) => void; note?: string }) {
  return <label className="m2-plugin-control m2-image-preview-editor"><span>{label}</span><TextArea aria-label={label} rows={8} spellCheck={false} value={value} onChange={event => onChange(event.target.value)} />{note && <small>{note}</small>}</label>
}
