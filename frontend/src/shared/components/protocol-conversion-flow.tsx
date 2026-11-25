import { useId, type ReactNode } from 'react'
import { ArrowDown, ArrowRight, Check, CircleAlert, CircleDashed, Layers3, LayoutDashboard, LoaderCircle, PencilLine, Route } from 'lucide-react'
import { Button } from '@/shared/components/primitives'
import { DetailNavigation, DetailNavigationItem } from '@/shared/components/detail-workspace'
import './protocol-conversion-flow.css'

export type ConversionNodeId = 'client_request' | 'image_request' | 'provider_request' | 'provider_response' | 'image_result' | 'client_response'
export type NodeState = 'input' | 'idle' | 'pending' | 'ready' | 'error' | 'unavailable'
export type ConversionNodeState = NodeState | { state: NodeState; label: string }

type ConversionNode = { title: string; direction: 'request' | 'response'; host: 'client' | 'gateway' | 'provider'; description: string }
export const conversionNodes: Record<ConversionNodeId, ConversionNode> = {
  client_request: { title: '下游请求', direction: 'request', host: 'client', description: '调用方发给 Media2API 的请求。' },
  image_request: { title: '请求中间态', direction: 'request', host: 'gateway', description: 'Media2API 解析后统一理解的图片请求。' },
  provider_request: { title: '上游请求', direction: 'request', host: 'provider', description: 'Media2API 转换后发给渠道的请求。' },
  provider_response: { title: '上游响应', direction: 'response', host: 'provider', description: '渠道返回给 Media2API 的响应。' },
  image_result: { title: '响应中间态', direction: 'response', host: 'gateway', description: 'Media2API 解析后统一理解的图片结果。' },
  client_response: { title: '下游响应', direction: 'response', host: 'client', description: 'Media2API 转换后返回调用方的响应。' },
}

const rows: { direction: 'request' | 'response'; label: string; nodes: ConversionNodeId[] }[] = [
  { direction: 'request', label: '请求去程', nodes: ['client_request', 'image_request', 'provider_request'] },
  { direction: 'response', label: '响应回程', nodes: ['provider_response', 'image_result', 'client_response'] },
]
const stateLabels: Record<NodeState, string> = { input: '可编辑', idle: '待预览', pending: '转换中', ready: '已就绪', error: '转换失败', unavailable: '未记录' }
const stateIcons = { input: PencilLine, idle: CircleDashed, pending: LoaderCircle, ready: Check, error: CircleAlert, unavailable: CircleDashed }

type Props = {
  clientLabel?: string
  providerLabel?: string
  clientIcon?: ReactNode
  providerIcon?: ReactNode
  selected?: ConversionNodeId
  onSelect?: (node: ConversionNodeId) => void
  states?: Partial<Record<ConversionNodeId, ConversionNodeState>>
  compact?: boolean
  viewerId?: string
}

export type ProtocolTraceSelection = 'overview' | ConversionNodeId
type TraceNavigationProps = Omit<Props, 'selected' | 'onSelect'> & {
  selected: ProtocolTraceSelection
  overviewDescription?: string
  onSelect: (node: ProtocolTraceSelection) => void
}

export function ProtocolTraceNavigation({ selected, overviewDescription = '请求结果、协议与执行摘要', onSelect, ...flow }: TraceNavigationProps) {
  return <div className="m2-protocol-trace-navigation">
    <DetailNavigation>
      <DetailNavigationItem icon={<LayoutDashboard size={16} />} title="概览" description={overviewDescription} selected={selected === 'overview'} controls={flow.viewerId ?? ''} onSelect={() => onSelect('overview')} />
    </DetailNavigation>
    <ProtocolConversionFlow {...flow} selected={selected === 'overview' ? undefined : selected} onSelect={node => onSelect(node)} />
  </div>
}

export function ProtocolConversionFlow({ clientLabel = '下游协议', providerLabel = '上游协议', clientIcon, providerIcon, selected, onSelect, states, viewerId, compact = false }: Props) {
  const instanceId = useId()
  const icons = { client: clientIcon ?? <Route size={20} />, gateway: <Layers3 size={20} />, provider: providerIcon ?? <Route size={20} /> }
  const protocols = { client: clientLabel, gateway: 'Media2API 内部结构', provider: providerLabel }
  function renderNode(id: ConversionNodeId) {
    const node = conversionNodes[id]
    const nodeState = states?.[id]
    const state = typeof nodeState === 'string' ? nodeState : nodeState?.state
    const stateLabel = typeof nodeState === 'object' ? nodeState.label : state ? stateLabels[state] : undefined
    const StateIcon = state ? stateIcons[state] : null
    const className = `m2-protocol-conversion-node${node.host === 'gateway' ? ' is-intermediate' : ''}${selected === id ? ' is-selected' : ''}`
    const content = <>
      <span className="m2-protocol-conversion-node-identity"><span className="m2-protocol-conversion-node-icon" aria-hidden="true">{icons[node.host]}</span><span className="m2-protocol-conversion-node-copy"><strong>{node.title}</strong>
      <span id={`${instanceId}-${id}-protocol`} className="m2-protocol-conversion-node-protocol">{protocols[node.host]}</span></span></span>
      {state && StateIcon && <span id={`${instanceId}-${id}-state`} className="m2-protocol-conversion-node-state" data-state={state}><StateIcon size={12} aria-hidden="true" />{stateLabel}</span>}
    </>
    return <li key={id} data-node={id}>
      {onSelect
        ? <Button type="button" variant="quiet" className={className} aria-label={node.title} aria-describedby={`${instanceId}-${id}-protocol${state ? ` ${instanceId}-${id}-state` : ''}`} aria-controls={viewerId} aria-pressed={selected === id} aria-busy={state === 'pending'} onClick={() => onSelect(id)}>{content}</Button>
        : <div className={className}>{content}</div>}
      {id !== 'provider_request' && id !== 'client_response' && <ArrowRight className="m2-protocol-conversion-arrow" size={14} aria-hidden="true" />}
    </li>
  }
  return <section className={"m2-protocol-conversion-flow" + (compact ? " is-compact" : "")} aria-label="协议转换完整流程">
    <div className="m2-protocol-conversion-columns" aria-hidden="true">
      <span><strong>调用方</strong><small>{clientLabel}</small></span>
      <span><strong>Media2API</strong><small>解析与转换</small></span>
      <span><strong>上游渠道</strong><small>{providerLabel}</small></span>
    </div>
    {rows.map((row, index) => <div key={row.direction} className={`m2-protocol-conversion-row is-${row.direction}`}>
      {index === 1 && <div className="m2-protocol-conversion-turn"><span>上游处理并返回</span><ArrowDown size={13} aria-hidden="true" /></div>}
      <ol aria-label={row.label}>{row.nodes.map(renderNode)}</ol>
    </div>)}
  </section>
}
