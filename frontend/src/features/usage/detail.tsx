import { ChevronDown, Copy, Eye, Image, Play } from 'lucide-react'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Button, StatusBadge } from '@/shared/components/primitives'
import { DetailRow } from '@/shared/components/structure'
import { EmptyState } from '@/shared/components/feedback'
import { DetailWorkspace } from '@/shared/components/detail-workspace'
import { CodeBlock } from '@/shared/components/code-block'
import { HttpResponseDocument } from '@/shared/components/http-response-document'
import { HttpRequestDocument } from '@/shared/components/http-request-document'
import { ProviderHTTPExchangeDocument } from '@/shared/components/provider-http-exchange-document'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { ProtocolStageDocument } from '@/shared/components/protocol-stage-document'
import { RecordedImageDocument } from '@/shared/components/recorded-image-document'
import { conversionNodes, ProtocolTraceNavigation, type ConversionNodeId, type ConversionNodeState } from '@/shared/components/protocol-conversion-flow'
import { failureClassLabel, formatDuration, formatUsageDate, operationLabel, protocolLabel, providerLiabilityLabel, resolveUsageDelivery, retryScopeLabel, statusLabel, statusDetailLabel, type UsageAttempt, type UsageDetail, type UsageExchange } from '@/shared/domain/usage'
import { isTerminalAttempt, isTerminalUsage, timelinePlacement, timelineSpan, type TimelineSpan } from './timeline'
import './detail.css'

type DetailSection = 'overview' | ConversionNodeId

const tokenFormatter = new Intl.NumberFormat('zh-CN')
function formatTokens(value?: string) { return value === undefined ? '—' : tokenFormatter.format(BigInt(value)) }

function attemptLabel(status: string) {
  return ({ SUBMITTING: '提交中', SUBMIT_RETRY_WAIT: '等待再次提交', ACCEPTED: '上游已接收', COMPLETION_PENDING: '整理生成结果', AMBIGUOUS: '确认上游结果', REVIEW_REQUIRED: '等待确认上游结果', REJECTED: '已拒绝', RETRYABLE_FAILED: '调用失败，可重试' } as Record<string, string>)[status] ?? statusDetailLabel(status)
}

function spanLabel(span: TimelineSpan) {
  return span.state === 'missing' ? '未记录' : span.state === 'invalid' ? '时间异常' : formatDuration(span.duration)
}

function useTimelineClock(active: boolean) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    let timer: number | undefined
    function sync() {
      window.clearInterval(timer)
      if (document.visibilityState === 'hidden') return
      setNow(Date.now())
      timer = window.setInterval(() => setNow(Date.now()), 1000)
    }
    sync()
    document.addEventListener('visibilitychange', sync)
    return () => { window.clearInterval(timer); document.removeEventListener('visibilitychange', sync) }
  }, [active])
  return now
}

function attemptSpan(attempt: UsageAttempt, jobActive: boolean, now: number) {
  return timelineSpan(attempt.submitted_at, attempt.terminal_at, jobActive && !isTerminalAttempt(attempt.status), now)
}

function timelineTime(value: number) {
  return new Date(value).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
}

function buildParsedFormPreview(detail: UsageDetail): string | null {
  const { job, prompt, image_request } = detail
  const summary: Record<string, unknown> = {
    model: job.model,
    operation: job.operation,
    expected_outputs: job.expected_outputs,
  }
  if (job.response_format) summary.response_format = job.response_format
  if (prompt) summary.prompt = prompt
  if (image_request && !image_request.truncated) {
    try {
      const parsed = JSON.parse(image_request.body) as Record<string, unknown>
      if (parsed.output && typeof parsed.output === 'object') summary.output = parsed.output
      if (parsed.generation && typeof parsed.generation === 'object') summary.generation = parsed.generation
      if (Array.isArray(parsed.assets) && parsed.assets.length > 0) {
        summary.inputs = parsed.assets.map((asset, index) => {
          const item = (asset && typeof asset === 'object' ? asset : {}) as Record<string, unknown>
          return {
            index: index + 1,
            id: item.id ?? `input_${index + 1}`,
            media_type: item.media_type ?? 'image/*',
            ...(item.pixels ? { pixels: item.pixels } : {}),
            ...(item.size_bytes !== undefined ? { size_bytes: item.size_bytes } : {}),
            data: '<IMAGE_DATA>',
          }
        })
      }
    } catch {
      // Keep basic scalar form summary if contract JSON cannot be parsed.
    }
  }
  return JSON.stringify(summary, null, 2)
}

function UsageTimeline({ detail, now, total }: { detail: UsageDetail; now: number; total: TimelineSpan }) {
  const jobActive = !isTerminalUsage(detail.job.status)
  const hasScale = total.duration !== undefined
  return <section className="m2-usage-timeline" aria-label="耗时分布">
    <div className="m2-usage-section-heading"><h3>耗时分布</h3><span>{total.state === 'running' ? '截至当前' : '按实际记录'}</span></div>
    <div className="m2-usage-timeline-row"><span>任务</span><div className="m2-usage-timeline-track" data-state={total.state}>{hasScale && <span className="m2-usage-timeline-bar is-total" style={{ left: 0, width: '100%' }} />}</div><strong>{spanLabel(total)}</strong></div>
    {detail.attempts.map(attempt => {
      const span = attemptSpan(attempt, jobActive, now)
      const position = timelinePlacement(span, total)
      const outside = hasScale && span.duration !== undefined && !position
      return <div className="m2-usage-timeline-row" key={attempt.id}>
        <span>第 {attempt.sequence} 次</span>
        <span className="m2-usage-timeline-track" data-state={outside ? 'invalid' : span.state}>{position && <span className="m2-usage-timeline-bar" style={{ left: `${position.left}%`, width: `${position.width}%` }} />}</span>
        <strong title={outside ? '调用时间超出任务区间' : undefined}>{outside ? '时间异常' : spanLabel(span)}</strong>
      </div>
    })}
    {hasScale && <div className="m2-usage-timeline-caption"><span>{timelineTime(total.start!)}</span><span>{total.state === 'running' ? '现在' : timelineTime(total.end!)}</span></div>}
    <p className="m2-usage-note">{total.state === 'missing' ? '任务结束时间未记录，无法定位调用在任务中的位置。' : total.state === 'invalid' ? '任务起止时间异常，无法显示时间轴。' : '横轴为任务实际耗时，各次调用分别显示；时间条不代表生成进度。'}</p>
    {detail.attempts_truncated && <p className="m2-usage-note">调用次数较多，仅显示前 100 次。</p>}
  </section>
}

function AttemptDetails({ attempt, span }: { attempt: UsageAttempt; span: TimelineSpan }) {
  return <div className="m2-usage-panel" aria-label={`第 ${attempt.sequence} 次调用详情`}>
    <div className="m2-usage-call-heading"><div className="m2-usage-call-identity"><span aria-hidden="true"><ProtocolIcon protocol={attempt.protocol} size={24} /></span><div><h3>{attempt.channel_name}</h3><p>{protocolLabel(attempt.protocol)} · {attempt.upstream_model_id}</p></div></div><StatusBadge status={attempt.status === 'SUCCEEDED' ? 'online' : isTerminalAttempt(attempt.status) ? 'error' : 'warning'}>{attemptLabel(attempt.status)}</StatusBadge></div>
    <dl className="m2-usage-call-facts"><div><dt>调用耗时</dt><dd>{span.state === 'running' ? `已运行 ${spanLabel(span)}` : spanLabel(span)}</dd></div><div><dt>上游 HTTP 状态</dt><dd>{attempt.upstream_status ? `HTTP ${attempt.upstream_status}` : '未记录'}</dd></div></dl>
    <div className="m2-usage-detail-rows">
      <DetailRow label="调用 ID" value={<code>{attempt.id}</code>} />
      <DetailRow label="渠道 ID" value={<code>{attempt.channel_id}</code>} />
      <DetailRow label="创建时间" value={formatUsageDate(attempt.created_at)} />
      <DetailRow label="提交上游" value={attempt.submitted_at ? formatUsageDate(attempt.submitted_at) : '未记录'} />
      <DetailRow label="调用结束" value={attempt.terminal_at ? formatUsageDate(attempt.terminal_at) : span.state === 'running' ? '尚未结束' : '未记录'} />
      {attempt.provider_request_id && <DetailRow label="上游请求 ID" value={<code>{attempt.provider_request_id}</code>} />}
      {(attempt.failure_class || attempt.retry_scope || attempt.provider_liability) && <DetailRow label="适配器结论" value={`${failureClassLabel(attempt.failure_class)} · ${retryScopeLabel(attempt.retry_scope)} · ${providerLiabilityLabel(attempt.provider_liability)}`} />}
    </div>
    {(attempt.error_code || attempt.error_message) && <div className="m2-usage-error"><strong>{attempt.error_code || '本次调用错误'}</strong><p>{attempt.error_message || '上游未提供错误描述'}</p></div>}
  </div>
}

function UsageOverview({ detail, total, now, artifacts, onSelectSection, onCopy }: { detail: UsageDetail; total: TimelineSpan; now: number; artifacts: ReactNode; onSelectSection: (section: DetailSection) => void; onCopy?: (value: string) => void }) {
  const { job } = detail
  const [previewExpanded, setPreviewExpanded] = useState(false)
  const badge = job.status === 'SUCCEEDED' ? 'online' : isTerminalUsage(job.status) ? 'error' : 'warning'
  const stageDetail = !isTerminalUsage(job.status) ? statusDetailLabel(job.status) : ''
  const delivery = resolveUsageDelivery({ ...job, artifacts: detail.artifacts.length ? detail.artifacts : job.artifacts })
  const outputCount = job.delivered_outputs ?? job.output_count
  const hasTokens = job.input_tokens !== undefined || job.output_tokens !== undefined
  return <div className="m2-usage-panel">
    <div className="m2-usage-outcome">
      <span>执行结果</span>
      <StatusBadge status={badge}>{statusLabel(job.status)}</StatusBadge>
      {stageDetail && stageDetail !== '处理中' && <span className="m2-usage-detail-stage">{stageDetail}</span>}
      {delivery && <span className={`m2-usage-detail-delivery is-${delivery.tone}`} title={delivery.detail}>{delivery.label}</span>}
      <span>{detail.exchanges?.at(-1) ? `HTTP ${detail.exchanges.at(-1)!.status}` : job.client_status_code ? `HTTP ${job.client_status_code}` : 'HTTP 状态未记录'}</span>
    </div>
    <div className="m2-usage-overview">
      <div><span>下游格式</span><strong className="m2-usage-protocol-identity"><span aria-hidden="true"><ProtocolIcon protocol={job.downstream_protocol} size={18} /></span>{protocolLabel(job.downstream_protocol)}</strong></div>
      <div><span>上游格式</span><strong className="m2-usage-protocol-identity">{job.upstream_protocol && <span aria-hidden="true"><ProtocolIcon protocol={job.upstream_protocol} size={18} /></span>}{job.upstream_protocol ? protocolLabel(job.upstream_protocol) : '尚未调用'}</strong></div>
      <div><span>交付输出</span><strong>{outputCount} / {job.expected_outputs}{delivery ? ` · ${delivery.shortLabel}` : ''}</strong></div>
      <div><span>渠道调用</span><strong>{detail.attempts.length}{detail.attempts_truncated ? '+' : ''} 次</strong></div>
      {hasTokens && <div><span>输入 Token</span><strong>{formatTokens(job.input_tokens)}</strong></div>}
      {hasTokens && <div><span>输出 Token</span><strong>{formatTokens(job.output_tokens)}</strong></div>}
    </div>
    {detail.prompt && <section className="m2-usage-overview-card" aria-label="提示词概览">
      <div className="m2-usage-section-heading">
        <h3>请求提示词</h3>
        {onCopy && <Button size="sm" variant="quiet" onClick={() => onCopy(detail.prompt)}><Copy size={13} />复制提示词</Button>}
      </div>
      <p className="m2-usage-overview-prompt">{detail.prompt}</p>
      {detail.prompt_truncated && <small className="m2-usage-note">提示词较长，仅显示前 65,536 个字符。</small>}
    </section>}
    {(job.status === 'SUCCEEDED' || detail.artifacts.length > 0) && <section className="m2-usage-overview-card" aria-label="交付产物概览">
      <div className="m2-usage-section-heading">
        <h3>输出结果与交付</h3>
        <div className="m2-usage-overview-actions">
          {detail.artifacts.length > 0 && <Button size="sm" variant="quiet" onClick={() => setPreviewExpanded(current => !current)}><Eye size={13} />{previewExpanded ? '收起预览' : `展开图片预览 (${detail.artifacts.length})`}</Button>}
          <Button size="sm" variant="quiet" onClick={() => onSelectSection('client_response')}>查看下游响应</Button>
        </div>
      </div>
      {delivery && <p className="m2-usage-note">{delivery.detail}</p>}
      {detail.artifacts.length > 0 ? <>
        {!previewExpanded && <ul className="m2-usage-artifact-meta-list">
          {detail.artifacts.slice(0, 6).map((item, idx) => <li key={item.id}>
            <strong>图片 {idx + 1}</strong>
            <span>{[
              item.width && item.height ? `${item.width} × ${item.height}` : '',
              item.media_type || '',
              item.size_bytes !== undefined ? `${Number(item.size_bytes).toLocaleString()} 字节` : '',
              item.content_status === 'EXTERNAL' ? '上游链接' : item.storage_location === 'OBJECT' ? '对象存储' : item.storage_location === 'LOCAL' ? '本地保存' : '',
            ].filter(Boolean).join(' · ')}</span>
          </li>)}
        </ul>}
        {previewExpanded && artifacts}
      </> : <p className="m2-usage-note">本次请求采用直通模式交付，平台未保存图片文件或上游原始链接。</p>}
    </section>}
    {(detail.error_code || detail.error_message) && <div className="m2-usage-error"><strong>执行诊断{detail.error_code ? ` · ${detail.error_code}` : ''}</strong><p>{detail.error_message || '未记录错误描述'}</p></div>}
    <UsageTimeline detail={detail} total={total} now={now} />
    <UsageAttempts detail={detail} now={now} />
    <div className="m2-usage-detail-rows"><DetailRow label="接收时间" value={formatUsageDate(job.created_at)} /><DetailRow label="最近更新" value={formatUsageDate(job.updated_at)} /><DetailRow label="结束时间" value={job.completed_at ? formatUsageDate(job.completed_at) : isTerminalUsage(job.status) ? '未记录' : '尚未结束'} /></div>
  </div>
}

function UsageAttempts({ detail, now }: { detail: UsageDetail; now: number }) {
  return <section className="m2-usage-attempts" aria-label="渠道调用明细">
    <div className="m2-usage-section-heading"><h3>渠道调用</h3><span>{detail.attempts.length}{detail.attempts_truncated ? '+' : ''} 次</span></div>
    {detail.attempts.length ? <div className="m2-usage-attempt-list">
      {detail.attempts.map(attempt => <details className="m2-usage-attempt" key={attempt.id}>
        <summary>
          <ChevronDown className="m2-usage-attempt-chevron" size={15} aria-hidden="true" />
          <span className="m2-usage-attempt-summary-main"><span className="m2-usage-attempt-icon" aria-hidden="true"><ProtocolIcon protocol={attempt.protocol} size={18} /></span><span><strong>第 {attempt.sequence} 次调用</strong><small>{attempt.channel_name} · {protocolLabel(attempt.protocol)}</small></span></span>
          <StatusBadge status={attempt.status === 'SUCCEEDED' ? 'online' : isTerminalAttempt(attempt.status) ? 'error' : 'warning'}>{attemptLabel(attempt.status)}</StatusBadge>
        </summary>
        <div className="m2-usage-attempt-body"><AttemptDetails attempt={attempt} span={attemptSpan(attempt, !isTerminalUsage(detail.job.status), now)} /></div>
      </details>)}
    </div> : <p className="m2-usage-note">尚未产生渠道调用。</p>}
    {detail.attempts_truncated && <p className="m2-usage-note">调用次数较多，仅显示前 100 次。</p>}
  </section>
}

function UsageClientRequest({ detail, exchange }: { detail: UsageDetail; exchange?: UsageExchange }) {
  const { job } = detail
  const hasRecordedJSON = exchange?.request_body_state === 'complete' && exchange.request_body !== ''
  const isMultipartOrNonJSON = exchange?.request_body_state === 'non_json'
  const parsedFormSummary = useMemo(() => isMultipartOrNonJSON ? buildParsedFormPreview(detail) : null, [detail, isMultipartOrNonJSON])
  return <>
    <div className="m2-usage-detail-rows"><DetailRow label="Job ID" value={<code>{job.id}</code>} /><DetailRow label="请求 ID" value={<code>{job.request_id}</code>} /><DetailRow label="接入 Key" value={<span>{job.client_key_prefix}•••• <code>{job.client_key_id}</code></span>} /><DetailRow label="公共模型" value={job.model} /><DetailRow label="操作" value={operationLabel(job.operation)} /></div>
    {!hasRecordedJSON && <div className="m2-usage-prompt"><h3>已解析提示词摘要</h3><p>{detail.prompt || '未记录提示词'}</p><small>{isMultipartOrNonJSON ? '表单上传请求不直接落盘原始二进制流，已在下方还原解析后的结构化表单字段摘要。' : '原始 JSON 请求正文未完整采集，此处为任务摘要。'}</small>{detail.prompt_truncated && <small>提示词较长，仅显示前 65,536 个字符。</small>}</div>}
    {isMultipartOrNonJSON && parsedFormSummary && <CodeBlock title="解析后的表单字段与输入摘要" value={parsedFormSummary} format="json" />}
    {exchange ? <HttpRequestDocument request={{
      method: exchange.method,
      path: exchange.path,
      contentType: exchange.request_content_type,
      headers: exchange.request_headers,
      body: exchange.request_body,
      bodyState: exchange.request_body_state,
      bodyTitle: '下游请求 JSON',
    }} /> : <p className="m2-usage-note">服务端没有采集这条记录的下游 HTTP 报文；旧记录无法补录。</p>}
  </>
}

function UsageProtocolStage({ node, detail, latestAttempt, artifacts, now }: { node: ConversionNodeId; detail: UsageDetail; latestAttempt?: UsageAttempt; artifacts: ReactNode; now: number }) {
  const attemptSummary = detail.attempts_truncated ? '已加载记录中最近一次渠道调用' : '最后一次渠道调用'
  if (node === 'image_request' || node === 'image_result') return <RecordedImageDocument stage={node} document={detail[node]} />
  const clientRequest = detail.exchanges?.find(exchange => exchange.request_body_state === 'complete' && exchange.request_body !== '')
    ?? detail.exchanges?.find(exchange => exchange.method === 'POST')
    ?? detail.exchanges?.[0]
  const latestResponse = detail.exchanges?.at(-1)
  if (node === 'client_response') return <ProtocolStageDocument stage={node} className="m2-usage-panel"><UsageClientResponse exchange={latestResponse} imageResult={detail.image_result} artifacts={artifacts} artifactsTruncated={detail.artifacts_truncated} /></ProtocolStageDocument>
  const body = node === 'client_request' ? <UsageClientRequest detail={detail} exchange={clientRequest} />
    : (node === 'provider_request' || node === 'provider_response') && detail.provider_exchanges?.length ? <ProviderHTTPExchangeDocument stage={node} exchanges={detail.provider_exchanges} attempts={detail.attempts} failedJob={detail.job.status === 'FAILED' && !detail.job.output_count} />
      : !latestAttempt ? <EmptyState title="尚无渠道调用记录" description="任务产生渠道调用后，可在这里查看对应的摘要与执行结果。" />
        : node === 'provider_request' ? <>
          <div className="m2-usage-detail-rows"><DetailRow label="渠道调用" value={`第 ${latestAttempt.sequence} 次 · ${latestAttempt.channel_name}`} /><DetailRow label="上游格式" value={<span className="m2-usage-protocol-identity"><ProtocolIcon protocol={latestAttempt.protocol} size={18} />{protocolLabel(latestAttempt.protocol)}</span>} /><DetailRow label="上游模型" value={latestAttempt.upstream_model_id} /><DetailRow label="提交上游" value={latestAttempt.submitted_at ? formatUsageDate(latestAttempt.submitted_at) : '未记录'} /></div>
          <p className="m2-usage-note">上游请求体未记录，历史数据无法补录。这里展示{attemptSummary}的路由摘要。{detail.attempts_truncated && '后续调用未包含在当前记录中。'}</p>
        </> : <>
          <p className="m2-usage-note">上游响应体未记录，历史数据无法补录。以下为{attemptSummary}的执行结果。{detail.attempts_truncated && '后续调用未包含在当前记录中。'}</p>
          <AttemptDetails attempt={latestAttempt} span={attemptSpan(latestAttempt, !isTerminalUsage(detail.job.status), now)} />
        </>
  return <ProtocolStageDocument stage={node} className="m2-usage-panel">{body}
    {node === 'provider_response' && detail.job.status === 'SUCCEEDED' && detail.artifacts.length > 0 &&
      <section className="m2-usage-response-artifacts" aria-label="任务最终输出">
        <div className="m2-usage-section-heading"><h3>任务最终输出</h3></div>
        {artifacts}
        {detail.artifacts_truncated && <p className="m2-usage-note">输出文件较多，仅显示前 100 个。</p>}
      </section>}
  </ProtocolStageDocument>
}

function UsageClientResponse({ exchange, imageResult, artifacts, artifactsTruncated }: { exchange?: NonNullable<UsageDetail['exchanges']>[number]; imageResult?: UsageDetail['image_result']; artifacts: ReactNode; artifactsTruncated: boolean }) {
  return <div className="m2-usage-response-document">
    <p className="m2-usage-note">本次请求的最新下游响应。图片字节与私密链接已自动脱敏占位，输出文件和响应中间态可在下方查看。</p>
    {exchange ? <HttpResponseDocument response={{
      method: exchange.method,
      path: exchange.path,
      status: exchange.status,
      headers: exchange.headers,
      body: exchange.body,
      bodyState: exchange.body_state,
      contentType: exchange.content_type,
      createdAt: exchange.created_at,
    }} /> : <p className="m2-usage-note">此历史记录没有保存下游 HTTP 响应正文，旧记录无法补录。</p>}
    <section className="m2-usage-response-artifacts">
      <div className="m2-usage-section-heading"><h3>响应中间态</h3><span>ImageResult</span></div>
      <RecordedImageDocument stage="image_result" document={imageResult} />
    </section>
    <section className="m2-usage-response-artifacts">
      <div className="m2-usage-section-heading"><h3>输出文件</h3>{(exchange?.status ?? 0) >= 400 && <span>本次 HTTP 调用失败</span>}</div>
      {artifacts}
      {artifactsTruncated && <p className="m2-usage-note">输出文件较多，仅显示前 100 个。</p>}
    </section>
  </div>
}

export function UsageDetailContent({ detail, artifacts, onOpenInPlayground, onCopy }: { detail: UsageDetail; artifacts: ReactNode; onOpenInPlayground?: () => void; onCopy?: (value: string) => void }) {
  const { job, attempts } = detail
  const latestAttempt = attempts.reduce<UsageAttempt | undefined>((latest, item) => !latest || item.sequence > latest.sequence ? item : latest, undefined)
  const providerProtocol = latestAttempt?.protocol ?? job.upstream_protocol
  const [selected, setSelected] = useState<DetailSection>('overview')
  const active = !isTerminalUsage(job.status)
  const now = useTimelineClock(active)
  const total = timelineSpan(job.created_at, job.completed_at, active, now)
  const clientRequest = detail.exchanges?.find(exchange => exchange.request_body_state === 'complete' && exchange.request_body !== '')
    ?? detail.exchanges?.find(exchange => exchange.method === 'POST')
    ?? detail.exchanges?.[0]
  const latestResponse = detail.exchanges?.at(-1)
  const current = selected
  const node = current in conversionNodes ? current as ConversionNodeId : undefined
  const title = current === 'overview' ? '概览' : node ? conversionNodes[node].title : '概览'
  const badge = job.status === 'SUCCEEDED' ? 'online' : isTerminalUsage(job.status) ? 'error' : 'warning'
  const clientRequestLabel = clientRequest?.request_body_state === 'complete' && clientRequest.request_body !== ''
    ? '已记录'
    : clientRequest?.request_body_state === 'non_json'
      ? '表单摘要'
      : '请求摘要'
  const outputCount = job.delivered_outputs ?? job.output_count
  const states: Partial<Record<ConversionNodeId, ConversionNodeState>> = {
    client_request: { state: 'ready', label: clientRequestLabel },
    image_request: { state: detail.image_request ? 'ready' : 'unavailable', label: detail.image_request ? '已记录' : '未记录' },
    provider_request: { state: detail.provider_exchanges?.length ? 'ready' : 'unavailable', label: detail.provider_exchanges?.length ? detail.provider_exchanges.length + ' 次已记录' : attempts.length ? '暂未采集' : '暂无调用' },
    provider_response: { state: detail.provider_exchanges?.length ? 'ready' : 'unavailable', label: detail.provider_exchanges?.length ? detail.provider_exchanges.length + ' 次已记录' : attempts.length ? '暂未采集' : '未记录' },
    image_result: { state: detail.image_result ? 'ready' : 'unavailable', label: detail.image_result ? '已记录' : '未记录' },
    client_response: latestResponse ? { state: latestResponse.status >= 400 ? 'error' : 'ready', label: `HTTP ${latestResponse.status}` } : { state: outputCount ? 'ready' : 'unavailable', label: outputCount ? '输出文件' : '暂无输出' },
  }
  const providerSummaryLabel = job.channel_name
    ? `${providerProtocol ? protocolLabel(providerProtocol) : '上游渠道'} · ${job.channel_name}`
    : providerProtocol ? protocolLabel(providerProtocol) : '尚未调用'
  return <div className="m2-usage-detail-content">
    <div className="m2-usage-detail-head">
      <span className="m2-usage-detail-icon"><Image size={17} aria-hidden="true" /></span>
      <div>
        <strong>{job.model}</strong>
        <small>{formatUsageDate(job.created_at)} · {operationLabel(job.operation)} · <code>Job {job.id.slice(-6)}</code></small>
      </div>
      {onOpenInPlayground && <Button size="sm" variant="quiet" onClick={onOpenInPlayground}><Play size={13} />带入测试运行</Button>}
      <StatusBadge status={badge}>{statusLabel(job.status)}</StatusBadge>
    </div>
    <DetailWorkspace label="请求详情工作台" navigationLabel="请求详情导航" contentLabel={`${title}内容`} contentTitle={title} selectedKey={current} navigation={({ showContent, contentId }) => {
      function select(key: DetailSection) {
        setSelected(key)
        showContent()
      }
      return <div className="m2-usage-flow-navigation">
        <div className="m2-usage-endpoint-summary">
          <span>客户端 · {protocolLabel(job.downstream_protocol)}</span>
          <strong>{clientRequest?.method ?? latestResponse?.method ?? 'POST'}</strong>
          <code>{clientRequest?.path ?? latestResponse?.path ?? operationLabel(job.operation)}</code>
        </div>
        <ProtocolTraceNavigation compact clientLabel={protocolLabel(job.downstream_protocol)} providerLabel={providerSummaryLabel} clientIcon={<ProtocolIcon protocol={job.downstream_protocol} size={20} />} providerIcon={providerProtocol ? <ProtocolIcon protocol={providerProtocol} size={20} /> : undefined} selected={current === 'overview' ? 'overview' : node ?? 'overview'} states={states} viewerId={contentId} overviewDescription={`${statusLabel(job.status)} · ${spanLabel(total)}`} onSelect={select} />
      </div>
    }}>
      {current === 'overview' ? <UsageOverview detail={detail} total={total} now={now} artifacts={artifacts} onSelectSection={setSelected} onCopy={onCopy} /> : node ? <UsageProtocolStage node={node} detail={detail} latestAttempt={latestAttempt} artifacts={artifacts} now={now} /> : null}
    </DetailWorkspace>
  </div>
}
