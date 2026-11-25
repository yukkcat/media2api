import { useState } from 'react'
import { FileQuestion } from 'lucide-react'
import { DetailWorkspace } from '@/shared/components/detail-workspace'
import { DetailRecordToolbar } from '@/shared/components/detail-record-toolbar'
import { Disclosure } from '@/shared/components/disclosure'
import { HttpRequestDocument } from '@/shared/components/http-request-document'
import { HttpResponseDocument } from '@/shared/components/http-response-document'
import { ProviderHTTPExchangeDocument } from '@/shared/components/provider-http-exchange-document'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { DetailRow } from '@/shared/components/structure'
import { RecordedImageDocument } from '@/shared/components/recorded-image-document'
import { ProtocolStageDocument } from '@/shared/components/protocol-stage-document'
import { conversionNodes, ProtocolTraceNavigation, type ConversionNodeId, type ProtocolTraceSelection, type ConversionNodeState } from '@/shared/components/protocol-conversion-flow'
import { Modal } from '@/shared/components/structure'
import { EmptyState, ErrorState, LoadingState } from '@/shared/ui'
import { isRequestEventPending, requestPhaseLabels, type RequestEvent, type RequestSnapshot, type ResponseSnapshot } from '@/shared/domain/http-exchange'
import { protocolLabel as formatProtocol, type UsageDetail } from '@/shared/domain/usage'
import './request-preview.css'

export type RequestPreview = { request: RequestSnapshot | null; events?: RequestEvent[]; protocol: string; protocolLabel: string; providerProtocol?: string; providerChannelLabel?: string }
type RuntimeRecord = { detail?: UsageDetail; pending: boolean; refreshing: boolean; canRefresh: boolean; error?: string; onRetry: () => void }
type Props = { preview: RequestPreview | null; error?: string; busy: boolean; runtime?: RuntimeRecord; onClose: () => void }

export function RequestPreviewDialog({ preview, error, busy, runtime, onClose }: Props) {
  return <Modal open title="请求详情" description="查看下游请求、统一中间态、上游请求及各阶段响应。" width="1100px" onClose={onClose} closeLabel="关闭请求详情" className="m2-detail-workspace-dialog m2-request-preview-dialog">
    {runtime?.canRefresh && <DetailRecordToolbar refreshing={runtime.refreshing} onRefresh={runtime.onRetry} />}
    {preview ? <RequestPreviewContent preview={preview} busy={busy} runtime={runtime} /> : <EmptyState icon={<FileQuestion size={26} />} title="请求信息尚不完整" description={error || '选择模型并填写提示词后显示请求预览。'} />}
  </Modal>
}

function eventStateLabel(event: RequestEvent) {
  const status = event.response ? `HTTP ${event.response.status}` : ''
  const state = ({ pending: '等待响应', headers_received: '接收正文中', completed: '已完成', failed: '失败', canceled: '已停止', interrupted: '已中断' } as const)[event.state]
  return [status, state].filter(Boolean).join(' · ')
}

function RequestPreviewContent({ preview, busy, runtime }: { preview: RequestPreview; busy: boolean; runtime?: RuntimeRecord }) {
  const [selected, setSelected] = useState<ProtocolTraceSelection>('overview')
  const { request, events = [], protocol, protocolLabel } = preview
  const recorded = events.length > 0
  const submission = events.find(event => event.phase === 'submit') ?? events[0]
  const activeRequest = submission ? submission.request : request
  const latestEvent = events.at(-1)
  const activeResponse = latestEvent?.response
  const node = selected === 'overview' ? undefined : conversionNodes[selected]
  const missing: ConversionNodeState = { state: 'unavailable', label: recorded ? '未采集' : '未发送' }
  const detail = runtime?.detail
  const providerProtocol = detail?.job.upstream_protocol ?? preview.providerProtocol
  const providerLabel = detail?.job.channel_name
    ? `${providerProtocol ? formatProtocol(providerProtocol) : '上游渠道'} · ${detail.job.channel_name}`
    : preview.providerChannelLabel ?? (providerProtocol ? formatProtocol(providerProtocol) : '自动路由')
  const providerExchanges = detail?.provider_exchanges ?? []
  const hasProviderExchanges = providerExchanges.length > 0
  const providerState: ConversionNodeState = hasProviderExchanges
    ? { state: 'ready', label: `${providerExchanges.length} 次已记录` }
    : runtime?.pending ? { state: 'pending', label: '读取中' }
      : !detail ? { state: 'unavailable', label: recorded ? '未读取' : '未发送' }
        : detail.attempts.length ? { state: 'unavailable', label: '暂未采集' }
          : { state: 'unavailable', label: recorded ? '暂无调用' : '未发送' }
  const states: Record<ConversionNodeId, ConversionNodeState> = {
    client_request: { state: activeRequest ? 'ready' : 'unavailable', label: !recorded ? '待发送' : activeRequest ? '已记录' : '未记录' },
    image_request: detail?.image_request ? { state: 'ready', label: '已记录' } : missing,
    provider_request: providerState,
    provider_response: providerState,
    image_result: detail?.image_result ? { state: 'ready', label: '已记录' } : missing,
    client_response: latestEvent && isRequestEventPending(latestEvent) ? { state: 'pending', label: activeResponse ? '接收正文中' : '等待响应' }
      : latestEvent && (latestEvent.state !== 'completed' || (activeResponse?.status ?? 0) >= 400) ? { state: 'error', label: activeResponse ? `HTTP ${activeResponse.status}` : '无响应' }
        : activeResponse ? { state: 'ready', label: `HTTP ${activeResponse.status}` } : missing,
  }
  const selectedKey = `${selected}:${(selected === 'client_response' ? latestEvent : submission)?.id ?? 'draft'}`
  const contentTitle = node?.title ?? '概览'
  const overviewDescription = latestEvent ? eventStateLabel(latestEvent) : recorded ? '请求已发送' : '等待发送'
  return <DetailWorkspace label="测试请求详情" navigationLabel="请求内容导航" contentLabel={`${contentTitle}内容`} contentTitle={contentTitle} selectedKey={selectedKey} navigation={({ showContent, contentId }) => <div className="m2-request-preview-navigation">
    <div className="m2-request-preview-summary"><span>客户端 · {protocolLabel}</span><strong>{activeRequest?.method ?? activeResponse?.method ?? '请求详情'}</strong><code>{activeRequest?.path ?? activeResponse?.path}</code></div>
    <ProtocolTraceNavigation compact clientLabel={protocolLabel} clientIcon={<ProtocolIcon protocol={protocol} size={20} />} providerLabel={providerLabel} providerIcon={providerProtocol ? <ProtocolIcon protocol={providerProtocol} size={20} /> : undefined} selected={selected} states={states} viewerId={contentId} overviewDescription={overviewDescription} onSelect={id => { setSelected(id); showContent() }} />
  </div>}>
    <div className="m2-request-preview-document">
      {selected === 'overview' ? <RequestOverview protocolLabel={protocolLabel} request={activeRequest} event={latestEvent} runtime={runtime} busy={busy} />
        : selected === 'client_request' && activeRequest ? <RequestDocument request={activeRequest} event={submission} protocolLabel={protocolLabel} />
        : selected === 'client_response' && activeResponse ? <ResponseDocument response={activeResponse} event={latestEvent!} />
            : recorded && (selected === 'provider_request' || selected === 'provider_response') && hasProviderExchanges ? <ProtocolStageDocument stage={selected}><ProviderHTTPExchangeDocument stage={selected} exchanges={providerExchanges} attempts={detail?.attempts ?? []} /></ProtocolStageDocument>
            : recorded && (selected === 'provider_request' || selected === 'provider_response') && runtime?.pending ? <ProtocolStageDocument stage={selected}><LoadingState label="正在读取服务端保存的上游报文…" /></ProtocolStageDocument>
              : recorded && (selected === 'provider_request' || selected === 'provider_response') && runtime?.error ? <ProtocolStageDocument stage={selected}><ErrorState message={runtime.error} onRetry={runtime.onRetry} /></ProtocolStageDocument>
          : recorded && (selected === 'image_request' || selected === 'image_result') ? <RecordedImageDocument stage={selected} document={detail?.[selected]} pending={runtime?.pending} error={runtime?.error} onRetry={runtime?.onRetry} />
            : <EmptyState icon={<FileQuestion size={26} />} title={emptyTitle(recorded, selected, node?.title ?? '请求阶段', latestEvent, busy, runtime)} description={emptyDescription(recorded, selected, latestEvent, runtime)} />}
    </div>
  </DetailWorkspace>
}

function RequestOverview({ protocolLabel, request, event, runtime, busy }: { protocolLabel: string; request: RequestSnapshot | null; event?: RequestEvent; runtime?: RuntimeRecord; busy: boolean }) {
  const status = busy ? '进行中' : !event ? '待发送' : event.state === 'completed' && (event.response?.status ?? 0) < 400 ? '成功' : event.state === 'canceled' ? '已取消' : event.state === 'failed' || event.state === 'interrupted' || (event.response?.status ?? 0) >= 400 ? '失败' : '已发送'
  const state = status === '成功' ? 'success' : status === '失败' ? 'error' : status === '进行中' ? 'pending' : 'neutral'
  const response = event?.response
  return <div className="m2-request-preview-overview">
    <div className="m2-request-preview-outcome" data-state={state}><span>本次请求</span><strong>{status}{response ? ` · HTTP ${response.status}` : ''}</strong></div>
    <div className="m2-request-preview-overview-facts">
      <DetailRow label="下游协议" value={protocolLabel} />
      <DetailRow label="请求方式" value={request?.method ?? '未发送'} />
      <DetailRow label="请求地址" value={request ? <code>{request.url}</code> : '未生成'} />
      <DetailRow label="执行阶段" value={event ? requestPhaseLabels[event.phase] : busy ? '提交中' : '等待提交'} />
      <DetailRow label="渠道调用" value={runtime?.detail ? `${runtime.detail.attempts.length} 次` : runtime?.pending ? '读取中' : '尚未读取'} />
      <DetailRow label="上游报文" value={runtime?.detail?.provider_exchanges?.length ? `${runtime.detail.provider_exchanges.length} 次已记录` : '查看各阶段'} />
    </div>
    <p className="m2-request-preview-note">按左侧阶段查看实际采集的 JSON 与图片中间态；没有采集的历史报文会明确标注，不用示例内容代替运行记录。</p>
  </div>
}

function emptyTitle(recorded: boolean, selected: ConversionNodeId, title: string, activeEvent: RequestEvent | undefined, busy: boolean, runtime?: RuntimeRecord) {
  if (!recorded) return '尚未发送请求'
  if (selected === 'client_request') return '本次调用的请求未记录'
  if (selected === 'client_response') return activeEvent?.error ? '本次调用未收到响应' : busy ? '正在等待下游响应' : '本次调用未记录响应'
  if (selected === 'provider_request' || selected === 'provider_response') {
    if (runtime?.pending) return '正在读取上游报文'
    if (runtime?.error) return '读取服务端记录失败'
    if (!runtime?.detail) return '上游记录尚未读取'
    return runtime.detail.attempts.length ? '上游报文暂未采集' : '暂无上游渠道调用'
  }
  return `${title}暂未采集`
}

function emptyDescription(recorded: boolean, selected: ConversionNodeId, activeEvent: RequestEvent | undefined, runtime?: RuntimeRecord) {
  if (!recorded) return '发送后由 Media2API 处理；本地请求预览不会调用渠道。'
  if (selected === 'client_request') return '旧记录只保留了响应，无法还原与它对应的请求。'
  if (selected === 'client_response') return activeEvent?.error ?? '收到实际 HTTP 响应后会在这里显示；连接中断时可能没有响应。'
  if (selected === 'provider_request' || selected === 'provider_response') {
    if (runtime?.pending) return '正在读取服务端保存的真实上游 HTTP 报文。'
    if (runtime?.error) return runtime.error
    if (!runtime?.detail) return '连接管理服务并读取任务详情后，才能显示服务端保存的上游 HTTP 报文。'
    return runtime.detail.attempts.length
      ? '这条记录没有保存上游 HTTP 报文，历史数据无法补录。新请求请确认已应用数据库迁移并重启服务。'
      : '本次运行尚未产生上游渠道调用。'
  }
  return '服务端尚未采集这一步的原始 HTTP 报文；协议转换预览中的示例不会作为运行记录。'
}

function RequestDocument({ request, event, protocolLabel }: { request: RequestSnapshot; event?: RequestEvent; protocolLabel: string }) {
  return <ProtocolStageDocument stage="client_request" className="m2-request-preview-document">
    <HttpRequestDocument request={{
      method: request.method,
      path: request.path,
      url: request.url,
      contentType: request.encoding === 'json' ? 'application/json' : request.encoding === 'multipart' ? 'multipart/form-data' : '',
      headers: request.headers,
      body: request.body,
      bodyState: request.body ? 'complete' : 'empty',
      bodyTitle: request.encoding === 'multipart' ? '表单字段' : '请求 JSON',
    }} />
    {request.mediaOmitted && <p className="m2-request-preview-note">图片字节已用 &lt;IMAGE_DATA&gt; 占位。</p>}
    {request.truncated && <p className="m2-request-preview-note">请求较长，预览已限长。</p>}
    <Disclosure title="调用信息"><dl className="m2-request-preview-facts"><div><dt>调用阶段</dt><dd>{event ? requestPhaseLabels[event.phase] : '待发送'}</dd></div><div><dt>调用格式</dt><dd>{protocolLabel}</dd></div><div><dt>请求方式</dt><dd>{request.method}</dd></div><div><dt>请求地址</dt><dd><code>{request.url}</code></dd></div><div><dt>内容格式</dt><dd>{request.encoding === 'json' ? 'application/json' : request.encoding === 'multipart' ? 'multipart/form-data' : '无请求体'}</dd></div></dl></Disclosure>
    <p className="m2-request-preview-note">{request.encoding === 'multipart' ? '表单请求由浏览器自动生成 Content-Type 边界。' : '请求发往 Media2API，由所选协议处理。'}</p>
  </ProtocolStageDocument>
}

function ResponseDocument({ response, event }: { response: ResponseSnapshot; event: RequestEvent }) {
  return <ProtocolStageDocument stage="client_response" className="m2-request-preview-document">
    <p className="m2-request-preview-note">本次请求的最新下游响应，任务完成后自动更新。</p>
    <HttpResponseDocument response={{
      ...response,
      bodyState: response.bodyState ?? (response.body ? 'complete' : 'empty'),
      contentType: response.headers['content-type'] ?? response.headers['Content-Type'],
    }} context={requestPhaseLabels[event.phase]} statusLabel={eventStateLabel(event)} error={event.error} />
  </ProtocolStageDocument>
}
