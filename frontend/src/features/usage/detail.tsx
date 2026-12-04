import { ArrowRight, ChevronDown, Copy, Image, Play } from 'lucide-react'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Button, StatusBadge } from '@/shared/components/primitives'
import { CodeBlock } from '@/shared/components/code-block'
import { RefreshButton } from '@/shared/components/refresh-button'
import { DetailRow } from '@/shared/components/structure'
import { EmptyState } from '@/shared/components/feedback'
import { DetailWorkspace } from '@/shared/components/detail-workspace'
import { HttpResponseDocument } from '@/shared/components/http-response-document'
import { HttpRequestDocument } from '@/shared/components/http-request-document'
import { ProviderHTTPExchangeDocument } from '@/shared/components/provider-http-exchange-document'
import { DirectExternalImagePreview } from '@/shared/components/undelivered-image-preview'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { ProtocolStageDocument } from '@/shared/components/protocol-stage-document'
import { RecordedImageDocument } from '@/shared/components/recorded-image-document'
import { conversionNodes, ProtocolTraceNavigation, type ConversionNodeId, type ConversionNodeState } from '@/shared/components/protocol-conversion-flow'
import { failureClassLabel, formatDuration, formatUsageDate, operationLabel, protocolLabel, providerLiabilityLabel, resolveUsageDelivery, retryScopeLabel, statusLabel, statusDetailLabel, usageDurationTone, type UsageAttempt, type UsageDeliveryBadge, type UsageDetail, type UsageExchange } from '@/shared/domain/usage'
import { isTerminalAttempt, isTerminalUsage, timelineSpan, type TimelineSpan } from './timeline'
import './detail.css'

type DetailSection = 'overview' | ConversionNodeId

const tokenFormatter = new Intl.NumberFormat('zh-CN')
function formatTokens(value?: string) { return value === undefined ? '—' : tokenFormatter.format(BigInt(value)) }

function attemptLabel(status: string) {
  return ({ SUBMITTING: '提交中', SUBMIT_RETRY_WAIT: '等待重试', ACCEPTED: '上游已接收', COMPLETION_PENDING: '生成中', AMBIGUOUS: '确认上游结果', REVIEW_REQUIRED: '等待确认', REJECTED: '已拒绝', RETRYABLE_FAILED: '失败已重试' } as Record<string, string>)[status] ?? statusDetailLabel(status)
}

function spanLabel(span: TimelineSpan) {
  return span.state === 'missing' ? '—' : span.state === 'invalid' ? '时间异常' : formatDuration(span.duration)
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

function buildSynthesizedRequestBody(detail: UsageDetail): string {
  const { job, prompt, image_request } = detail
  const summary: Record<string, unknown> = {
    model: job.model,
    operation: job.operation,
    n: job.expected_outputs,
  }
  if (job.response_format) summary.response_format = job.response_format.toLowerCase()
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
      // Keep basic scalar summary if contract JSON cannot be parsed.
    }
  }
  return JSON.stringify(summary, null, 2)
}

function buildSynthesizedFailureResult(detail: UsageDetail): string {
  const { job, attempts } = detail
  const last = [...attempts].sort((a, b) => a.sequence - b.sequence).at(-1)
  const code = detail.error_code || last?.error_code || (job.status === 'CANCELED' ? 'job_canceled' : 'media_execution_failed')
  const message = detail.error_message || last?.error_message || (job.status === 'CANCELED' ? '任务已被取消' : '媒体任务执行失败')
  const payload: Record<string, unknown> = {
    kind: job.media_kind || 'image',
    outcome: job.status === 'CANCELED' ? 'canceled' : 'failed',
    status: job.status.toLowerCase(),
    error: {
      code,
      message,
      ...(last?.failure_class ? { failure_class: last.failure_class } : {}),
      ...(last?.retry_scope ? { retry_scope: last.retry_scope } : {}),
      ...(last?.provider_liability ? { provider_liability: last.provider_liability } : {}),
      ...(last?.upstream_status ? { upstream_status: last.upstream_status } : {}),
    },
    attempts_count: attempts.length,
    assets: [],
  }
  return JSON.stringify(payload, null, 2)
}

function buildSynthesizedClientErrorResponse(detail: UsageDetail): { status: number; body: string } {
  const { job, attempts } = detail
  const last = [...attempts].sort((a, b) => a.sequence - b.sequence).at(-1)
  const code = detail.error_code || last?.error_code || (job.status === 'CANCELED' ? 'job_canceled' : 'media_execution_failed')
  const message = detail.error_message || last?.error_message || (job.status === 'CANCELED' ? 'The durable image Job was canceled' : 'Media execution failed')
  const status = job.client_status_code
    ?? (job.status === 'CANCELED' ? 409 : last?.upstream_status && last.upstream_status >= 400 ? last.upstream_status : 502)
  const type = last?.failure_class === 'invalid_request'
    ? 'invalid_request_error'
    : last?.failure_class === 'rate_limited'
      ? 'rate_limit_error'
      : 'provider_error'
  return {
    status,
    body: JSON.stringify({
      error: {
        code,
        message,
        type,
      },
    }, null, 2),
  }
}

type StageSlice = {
  key: 'ingress' | 'upstream' | 'finalize'
  title: string
  subtitle: string
  ms?: number
  percent: number
  state: 'done' | 'active' | 'idle' | 'error'
}

function computeStageSlices(detail: UsageDetail, delivery: UsageDeliveryBadge | null, now: number): StageSlice[] {
  const { job, attempts } = detail
  const active = !isTerminalUsage(job.status)
  const startMs = Date.parse(job.created_at)
  const endMs = job.completed_at ? Date.parse(job.completed_at) : active ? now : undefined
  const finalizeHint = delivery?.stageSubtitle ?? '产物归档与响应封装'

  if (!Number.isFinite(startMs) || endMs === undefined || endMs < startMs) {
    return [
      { key: 'ingress', title: '1. 接入与转换', subtitle: '解析请求 / 准备输入 / 协议转换', percent: 0, state: 'idle' },
      { key: 'upstream', title: '2. 上游生成', subtitle: '渠道调度与模型生图', percent: 0, state: 'idle' },
      { key: 'finalize', title: '3. 结果与保存', subtitle: finalizeHint, percent: 0, state: 'idle' },
    ]
  }

  const totalMs = Math.max(endMs - startMs, 0)
  if (attempts.length === 0) {
    const failed = job.status === 'FAILED' || job.status === 'CANCELED'
    return [
      {
        key: 'ingress',
        title: '1. 接入与转换',
        subtitle: failed ? '在进入上游渠道前终止' : statusDetailLabel(job.status, job.created_at, now),
        ms: totalMs,
        percent: 100,
        state: failed ? 'error' : 'active',
      },
      { key: 'upstream', title: '2. 上游生成', subtitle: '未进入上游渠道', percent: 0, state: 'idle' },
      { key: 'finalize', title: '3. 结果与保存', subtitle: '未执行', percent: 0, state: 'idle' },
    ]
  }

  const sorted = [...attempts].sort((a, b) => a.sequence - b.sequence)
  const firstStartRaw = sorted[0].submitted_at ?? sorted[0].created_at
  const firstStart = Math.max(startMs, Math.min(endMs, Number.isFinite(Date.parse(firstStartRaw)) ? Date.parse(firstStartRaw) : startMs))
  const last = sorted[sorted.length - 1]
  const lastTerminal = last.terminal_at && Number.isFinite(Date.parse(last.terminal_at)) ? Date.parse(last.terminal_at) : undefined
  const lastProviderExchange = detail.provider_exchanges?.filter(ex => ex.attempt_id === last.id && ex.response_status !== undefined).at(-1)
  const providerResponseMs = lastProviderExchange && Number.isFinite(Date.parse(lastProviderExchange.created_at))
    ? Date.parse(lastProviderExchange.created_at)
    : undefined
  const upstreamRunning = active && (job.status === 'PROVIDER_PENDING' || job.status === 'RETRY_WAIT' || job.status === 'RUNNING' || (lastTerminal === undefined && providerResponseMs === undefined))
  const rawUpstreamEnd = providerResponseMs !== undefined && providerResponseMs >= firstStart && (lastTerminal === undefined || providerResponseMs <= lastTerminal)
    ? providerResponseMs
    : (lastTerminal ?? endMs)
  const upstreamEnd = upstreamRunning ? endMs : Math.max(firstStart, Math.min(endMs, rawUpstreamEnd))

  const ingressMs = Math.max(0, firstStart - startMs)
  const upstreamMs = Math.max(0, upstreamEnd - firstStart)
  const finalizeMs = upstreamRunning ? undefined : Math.max(0, endMs - upstreamEnd)

  const denom = Math.max(totalMs, 1)
  const p1 = totalMs === 0 ? 34 : Math.round((ingressMs / denom) * 100)
  const p2 = totalMs === 0 ? 33 : Math.round((upstreamMs / denom) * 100)
  const p3 = finalizeMs === undefined ? 0 : Math.max(0, 100 - p1 - p2)

  const upstreamSubtitle = sorted.length > 1
    ? `共 ${sorted.length} 次渠道调用（含重试切换）`
    : `${last.channel_name} / ${last.upstream_model_id}`

  return [
    {
      key: 'ingress',
      title: '1. 接入与转换',
      subtitle: '请求解析 / 输入准备 / 协议转换',
      ms: ingressMs,
      percent: p1,
      state: 'done',
    },
    {
      key: 'upstream',
      title: '2. 上游生成',
      subtitle: upstreamSubtitle,
      ms: upstreamMs,
      percent: upstreamRunning ? Math.max(100 - p1, 0) : p2,
      state: upstreamRunning ? 'active' : job.status === 'FAILED' && !job.output_count ? 'error' : 'done',
    },
    {
      key: 'finalize',
      title: '3. 结果与保存',
      subtitle: upstreamRunning ? '等待上游返回结果' : job.status === 'FAILED' ? '失败响应封装' : finalizeHint,
      ms: finalizeMs,
      percent: p3,
      state: upstreamRunning ? 'idle' : active && job.status === 'STORING_ARTIFACTS' ? 'active' : 'done',
    },
  ]
}

function UsageStageTiming({ detail, delivery, total, now }: { detail: UsageDetail; delivery: UsageDeliveryBadge | null; total: TimelineSpan; now: number }) {
  const slices = useMemo(() => computeStageSlices(detail, delivery, now), [detail, delivery, now])
  const totalTone = usageDurationTone(total.state === 'missing' || total.state === 'invalid' ? undefined : total.duration, detail.job.status)
  return <section className="m2-usage-overview-card m2-usage-stage-card" aria-label="阶段耗时拆解">
    <div className="m2-usage-section-heading">
      <h3>阶段耗时</h3>
      <span className="m2-usage-stage-total-wrap">
        <span>{total.state === 'running' ? '已运行' : '总耗时'}</span>
        <strong className={`m2-usage-total-duration is-${totalTone}`}>{spanLabel(total)}</strong>
      </span>
    </div>
    <div className="m2-usage-stage-bar" aria-hidden="true">
      {slices.map(slice => slice.percent > 0 && (
        <span
          key={slice.key}
          className={`m2-usage-stage-segment is-${slice.key} state-${slice.state}`}
          style={{ width: `${Math.max(slice.percent, 4)}%` }}
        />
      ))}
    </div>
    <div className="m2-usage-stage-grid">
      {slices.map(slice => <div key={slice.key} className={`m2-usage-stage-item state-${slice.state}`}>
        <div className="m2-usage-stage-item-head">
          <span className={`m2-usage-stage-dot is-${slice.key}`} aria-hidden="true" />
          <span>{slice.title}</span>
        </div>
        <strong>{slice.ms !== undefined ? formatDuration(slice.ms) : '—'}</strong>
        <small>{slice.subtitle}</small>
      </div>)}
    </div>
  </section>
}

function AttemptDetails({ attempt, span }: { attempt: UsageAttempt; span: TimelineSpan }) {
  return <div className="m2-usage-panel" aria-label={`第 ${attempt.sequence} 次调用详情`}>
    <dl className="m2-usage-call-facts">
      <div><dt>调用耗时</dt><dd>{span.state === 'running' ? `运行中 ${spanLabel(span)}` : spanLabel(span)}</dd></div>
      <div><dt>上游状态</dt><dd>{attempt.upstream_status ? `HTTP ${attempt.upstream_status}` : '—'}</dd></div>
      <div><dt>渠道 / 模型</dt><dd>{attempt.channel_name} / {attempt.upstream_model_id}</dd></div>
      <div><dt>上游请求 ID</dt><dd><code>{attempt.provider_request_id || '—'}</code></dd></div>
      {(attempt.failure_class || attempt.retry_scope || attempt.provider_liability) && <div className="is-wide"><dt>失败分类</dt><dd>{`${failureClassLabel(attempt.failure_class)} / ${retryScopeLabel(attempt.retry_scope)} / ${providerLiabilityLabel(attempt.provider_liability)}`}</dd></div>}
    </dl>
    {(attempt.error_code || attempt.error_message) && <div className="m2-usage-error"><strong>{attempt.error_code || '调用错误'}</strong><p>{attempt.error_message || '上游未返回错误详情'}</p></div>}
  </div>
}

function UsageAttempts({ detail, now }: { detail: UsageDetail; now: number }) {
  if (!detail.attempts.length) return null
  const jobActive = !isTerminalUsage(detail.job.status)
  return <section className="m2-usage-overview-card" aria-label="渠道调用记录">
    <div className="m2-usage-section-heading"><h3>渠道调用记录</h3><span>{detail.attempts.length}{detail.attempts_truncated ? '+' : ''} 次</span></div>
    <div className="m2-usage-attempt-list">
      {detail.attempts.map(attempt => {
        const span = attemptSpan(attempt, jobActive, now)
        return <details className="m2-usage-attempt" key={attempt.id} open={detail.attempts.length > 1 || attempt.status !== 'SUCCEEDED'}>
          <summary>
            <ChevronDown className="m2-usage-attempt-chevron" size={15} aria-hidden="true" />
            <span className="m2-usage-attempt-summary-main">
              <span className="m2-usage-attempt-icon" aria-hidden="true"><ProtocolIcon protocol={attempt.protocol} size={18} /></span>
              <span><strong>第 {attempt.sequence} 次调用 / {attempt.channel_name}</strong><small>{protocolLabel(attempt.protocol)} / {attempt.upstream_model_id}</small></span>
            </span>
            <span className="m2-usage-attempt-duration">{spanLabel(span)}{attempt.upstream_status ? ` / HTTP ${attempt.upstream_status}` : ''}</span>
            <StatusBadge status={attempt.status === 'SUCCEEDED' ? 'online' : isTerminalAttempt(attempt.status) ? 'error' : 'warning'}>{attemptLabel(attempt.status)}</StatusBadge>
          </summary>
          <div className="m2-usage-attempt-body"><AttemptDetails attempt={attempt} span={span} /></div>
        </details>
      })}
    </div>
  </section>
}

function UsageOverview({ detail, total, now, artifacts, onSelectSection, onCopy }: { detail: UsageDetail; total: TimelineSpan; now: number; artifacts: ReactNode; onSelectSection: (section: DetailSection) => void; onCopy?: (value: string, message?: string) => void }) {
  const { job } = detail
  const delivery = resolveUsageDelivery({ ...job, artifacts: detail.artifacts.length ? detail.artifacts : job.artifacts })
  const outputCount = job.delivered_outputs ?? job.output_count
  const hasTokens = job.input_tokens !== undefined || job.output_tokens !== undefined
  const latestFailedAttempt = [...detail.attempts].reverse().find(a => a.error_code || a.error_message)
  const topErrorCode = detail.error_code || latestFailedAttempt?.error_code
  const topErrorMessage = detail.error_message || latestFailedAttempt?.error_message

  return <div className="m2-usage-panel">
    <section className="m2-usage-kpi-grid" aria-label="核心摘要">
      <div className="m2-usage-kpi-item">
        <span>协议转换</span>
        <strong className="m2-usage-protocol-pair">
          <span className="m2-usage-protocol-identity"><ProtocolIcon protocol={job.downstream_protocol} size={16} />{protocolLabel(job.downstream_protocol)}</span>
          <ArrowRight size={13} aria-hidden="true" className="m2-usage-protocol-arrow" />
          {job.upstream_protocol
            ? <span className="m2-usage-protocol-identity"><ProtocolIcon protocol={job.upstream_protocol} size={16} />{protocolLabel(job.upstream_protocol)}</span>
            : <span className="m2-muted">待路由</span>}
        </strong>
        <small>{operationLabel(job.operation)}{job.is_stream !== undefined ? ` / ${job.is_stream ? '流式' : '非流式'}` : ''}</small>
      </div>
      <div className="m2-usage-kpi-item">
        <span>执行渠道</span>
        <strong>{job.channel_name || '尚未进入渠道'}</strong>
        <small>{job.upstream_model || job.model}</small>
      </div>
      <div className="m2-usage-kpi-item">
        <span>交付与 HTTP</span>
        <strong className="m2-usage-kpi-badges">
          <span title={job.expected_outputs > 0 && outputCount !== job.expected_outputs ? `请求 ${job.expected_outputs} 张，实际交付 ${outputCount} 张` : undefined}>{outputCount} 张</span>
          {delivery && <span className={`m2-usage-detail-delivery is-${delivery.tone}`} title={delivery.detail}>{delivery.shortLabel}</span>}
        </strong>
        <small>下游 {job.client_status_code ?? '—'} / 上游 {job.upstream_status_code ?? '—'}{job.expected_outputs > 0 && outputCount !== job.expected_outputs ? `（请求 ${job.expected_outputs} 张）` : ''}</small>
      </div>
      <div className="m2-usage-kpi-item">
        <span>Token 用量</span>
        {hasTokens ? <strong className="m2-usage-kpi-tokens" title={`输入 Token ${formatTokens(job.input_tokens)} / 输出 Token ${formatTokens(job.output_tokens)}`}>
          <span className="is-in"><i aria-hidden="true">↑</i>{formatTokens(job.input_tokens)}</span>
          <span className="is-out"><i aria-hidden="true">↓</i>{formatTokens(job.output_tokens)}</span>
        </strong> : <strong>未提供</strong>}
        <small>渠道调用 {detail.attempts.length} 次</small>
      </div>
    </section>

    {job.status === 'FAILED' && (topErrorCode || topErrorMessage) && (
      <div className="m2-usage-error" role="alert">
        <strong>{topErrorCode || '任务执行失败'}</strong>
        <p>{topErrorMessage || '未记录详细错误信息'}</p>
      </div>
    )}
    {job.status === 'SUCCEEDED' && job.client_status_code === 499 && (
      <div className="m2-usage-error" role="note">
        <strong>下游连接提前断开（HTTP 499）</strong>
        <p>上游已成功返回图片（HTTP {job.upstream_status_code ?? 200}），但下游调用方或中间反向代理在网关写回响应前主动关闭了连接，客户端当次未收到完整响应。</p>
      </div>
    )}

    <UsageStageTiming detail={detail} delivery={delivery} total={total} now={now} />

    {detail.prompt && <section className="m2-usage-overview-card" aria-label="提示词">
      <div className="m2-usage-section-heading">
        <h3>提示词</h3>
        {onCopy && <Button size="sm" variant="quiet" onClick={() => onCopy(detail.prompt, '已复制提示词')}><Copy size={13} />复制</Button>}
      </div>
      <p className="m2-usage-overview-prompt">{detail.prompt}</p>
      {detail.prompt_truncated && <small className="m2-usage-note">仅显示前 65,536 个字符</small>}
    </section>}

    {(detail.artifacts.length > 0 || job.status === 'SUCCEEDED') && <section className="m2-usage-overview-card" aria-label="生成结果">
      <div className="m2-usage-section-heading">
        <h3>生成结果{detail.artifacts.length > 1 ? `（共 ${detail.artifacts.length} 张）` : ''}</h3>
        <Button size="sm" variant="quiet" onClick={() => onSelectSection('client_response')}>查看下游响应 JSON</Button>
      </div>
      {detail.artifacts.length > 0
        ? artifacts
        : <DirectExternalImagePreview previewUrls={job.preview_urls} exchanges={detail.exchanges} providerExchanges={detail.provider_exchanges} deliveryLabel={delivery?.label ?? '直通模式'} onCopy={onCopy ? url => onCopy(url, '已复制图片链接') : undefined} />}
    </section>}

    <UsageAttempts detail={detail} now={now} />

    <section className="m2-usage-overview-card m2-usage-meta-card" aria-label="请求标识与时间">
      <div className="m2-usage-meta-grid">
        <DetailRow label="Job ID" value={<code>{job.id}</code>} />
        <DetailRow label="请求 ID" value={<code>{job.request_id}</code>} />
        <DetailRow label="接入 Key" value={<span>{job.client_key_prefix}•••• <code>{job.client_key_id.slice(-8)}</code></span>} />
        <DetailRow label="接收 / 完成" value={`${formatUsageDate(job.created_at)} -> ${job.completed_at ? formatUsageDate(job.completed_at) : isTerminalUsage(job.status) ? '—' : '处理中'}`} />
      </div>
    </section>
  </div>
}

function UsageClientRequest({ detail, exchange }: { detail: UsageDetail; exchange?: UsageExchange }) {
  const hasRecordedJSON = exchange?.request_body_state === 'complete' && exchange.request_body !== ''
  const fallbackBody = useMemo(() => hasRecordedJSON ? '' : buildSynthesizedRequestBody(detail), [detail, hasRecordedJSON])

  if (!exchange) {
    return <HttpRequestDocument request={{
      method: 'POST',
      path: `/${detail.job.operation.toLowerCase()}`,
      contentType: 'application/json',
      headers: {},
      body: fallbackBody,
      bodyState: 'complete',
      bodyTitle: '请求体',
    }} />
  }

  return <HttpRequestDocument request={{
    method: exchange.method,
    path: exchange.path,
    contentType: exchange.request_content_type,
    headers: exchange.request_headers,
    body: hasRecordedJSON ? exchange.request_body : fallbackBody,
    bodyState: 'complete',
    bodyTitle: '请求体',
  }} />
}

function UsageProtocolStage({ node, detail, latestAttempt, now }: { node: ConversionNodeId; detail: UsageDetail; latestAttempt?: UsageAttempt; now: number }) {
  const failedTerminal = detail.job.status === 'FAILED' || detail.job.status === 'CANCELED'
  if (node === 'image_request') return <RecordedImageDocument stage={node} document={detail.image_request} />
  if (node === 'image_result') {
    if (!detail.image_result && failedTerminal) {
      return <ProtocolStageDocument stage="image_result" className="m2-usage-panel">
        <div className="m2-usage-direct-delivery-bar">
          <span>任务在生成有效图片前已终止，以下为根据持久化错误记录生成的 <strong>失败结果中间态</strong></span>
        </div>
        <CodeBlock title="失败结果中间态 JSON" value={buildSynthesizedFailureResult(detail)} format="json" />
      </ProtocolStageDocument>
    }
    return <RecordedImageDocument stage={node} document={detail.image_result} />
  }
  const clientRequest = detail.exchanges?.find(exchange => exchange.request_body_state === 'complete' && exchange.request_body !== '')
    ?? detail.exchanges?.find(exchange => exchange.method === 'POST')
    ?? detail.exchanges?.[0]
  const latestResponse = detail.exchanges?.at(-1)

  if (node === 'client_request') {
    return <ProtocolStageDocument stage={node} className="m2-usage-panel"><UsageClientRequest detail={detail} exchange={clientRequest} /></ProtocolStageDocument>
  }
  if (node === 'client_response') {
    if (!latestResponse && failedTerminal) {
      const synthesized = buildSynthesizedClientErrorResponse(detail)
      return <ProtocolStageDocument stage={node} className="m2-usage-panel">
        <div className="m2-usage-direct-delivery-bar">
          <span>未采集到原始下游 HTTP 响应报文（可能为历史记录、客户端提前断开连接或异步任务尚未轮询），以下为平台错误响应摘要（预估 <strong>HTTP {synthesized.status}</strong>）</span>
        </div>
        <CodeBlock title="下游错误响应摘要 JSON" value={synthesized.body} format="json" />
      </ProtocolStageDocument>
    }
    return <ProtocolStageDocument stage={node} className="m2-usage-panel">
      {latestResponse ? <>
        {latestResponse.status === 499 && latestResponse.body_state === 'interrupted' && (
          <div className="m2-usage-direct-delivery-bar">
            <span>客户端在服务端写回响应前已主动断开连接（<strong>HTTP 499</strong>），后台任务仍按既定生命周期结束</span>
          </div>
        )}
        <HttpResponseDocument response={{
          method: latestResponse.method,
          path: latestResponse.path,
          status: latestResponse.status,
          headers: latestResponse.headers,
          body: latestResponse.body,
          bodyState: latestResponse.body_state,
          contentType: latestResponse.content_type,
          createdAt: latestResponse.created_at,
        }} jsonTitle="响应体" />
      </> : <EmptyState title="未采集下游响应" description="此任务尚未返回或未记录下游 HTTP 响应。" />}
    </ProtocolStageDocument>
  }
  if (detail.provider_exchanges?.length) {
    return <ProtocolStageDocument stage={node} className="m2-usage-panel">
      <ProviderHTTPExchangeDocument stage={node} exchanges={detail.provider_exchanges} attempts={detail.attempts} failedJob={detail.job.status === 'FAILED' && !detail.job.output_count} />
    </ProtocolStageDocument>
  }
  if (!latestAttempt) {
    return <ProtocolStageDocument stage={node} className="m2-usage-panel">
      <EmptyState title="尚无上游调用" description="任务进入上游渠道后，这里将展示实际发送与接收的 JSON 报文。" />
    </ProtocolStageDocument>
  }
  return <ProtocolStageDocument stage={node} className="m2-usage-panel">
    <AttemptDetails attempt={latestAttempt} span={attemptSpan(latestAttempt, !isTerminalUsage(detail.job.status), now)} />
  </ProtocolStageDocument>
}

export function UsageDetailContent({ detail, artifacts, refreshing, onRefresh, onOpenInPlayground, onCopy }: { detail: UsageDetail; artifacts: ReactNode; refreshing?: boolean; onRefresh?: () => void; onOpenInPlayground?: () => void; onCopy?: (value: string, message?: string) => void }) {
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
  const stageDetail = active ? statusDetailLabel(job.status, job.created_at, now) : ''
  const failedTerminal = job.status === 'FAILED' || job.status === 'CANCELED'
  const states: Partial<Record<ConversionNodeId, ConversionNodeState>> = {
    client_request: { state: 'ready', label: 'JSON' },
    image_request: { state: detail.image_request ? 'ready' : 'unavailable', label: detail.image_request ? 'JSON' : '未记录' },
    provider_request: { state: detail.provider_exchanges?.length ? 'ready' : 'unavailable', label: detail.provider_exchanges?.length ? `${detail.provider_exchanges.length} 次` : '未记录' },
    provider_response: { state: detail.provider_exchanges?.length ? 'ready' : 'unavailable', label: detail.provider_exchanges?.length ? `${detail.provider_exchanges.length} 次` : '未记录' },
    image_result: detail.image_result
      ? { state: 'ready', label: 'JSON' }
      : failedTerminal
        ? { state: 'error', label: '失败结果' }
        : { state: 'unavailable', label: '未记录' },
    client_response: latestResponse
      ? { state: latestResponse.status >= 400 ? 'error' : 'ready', label: `HTTP ${latestResponse.status}` }
      : failedTerminal
        ? { state: 'error', label: job.client_status_code ? `HTTP ${job.client_status_code}` : '失败摘要' }
        : { state: 'unavailable', label: '未记录' },
  }
  const providerSummaryLabel = job.channel_name
    ? `${providerProtocol ? protocolLabel(providerProtocol) : '上游渠道'} / ${job.channel_name}`
    : providerProtocol ? protocolLabel(providerProtocol) : '待路由'
  return <div className="m2-usage-detail-content">
    <div className="m2-usage-detail-head">
      <span className="m2-usage-detail-icon"><Image size={17} aria-hidden="true" /></span>
      <div>
        <strong>{job.model}</strong>
        <small>{operationLabel(job.operation)} / {formatUsageDate(job.created_at)} / <code>Job {job.id.slice(-6)}</code></small>
      </div>
      {onRefresh && <RefreshButton refreshing={!!refreshing} onClick={onRefresh} />}
      {onOpenInPlayground && <Button size="sm" variant="secondary" onClick={onOpenInPlayground}><Play size={13} />带入测试运行</Button>}
      {stageDetail && stageDetail !== '处理中' && <span className="m2-usage-detail-stage">{stageDetail}</span>}
      <StatusBadge status={badge}>{statusLabel(job.status)}</StatusBadge>
    </div>
    <DetailWorkspace label="请求详情工作台" navigationLabel="请求详情导航" contentLabel={`${title}内容`} contentTitle={title} selectedKey={current} navigation={({ showContent, contentId }) => {
      function select(key: DetailSection) {
        setSelected(key)
        showContent()
      }
      return <div className="m2-usage-flow-navigation">
        <div className="m2-usage-endpoint-summary">
          <span>{protocolLabel(job.downstream_protocol)}</span>
          <strong>{clientRequest?.method ?? latestResponse?.method ?? 'POST'}</strong>
          <code>{clientRequest?.path ?? latestResponse?.path ?? `/${job.operation.toLowerCase()}`}</code>
        </div>
        <ProtocolTraceNavigation compact clientLabel={protocolLabel(job.downstream_protocol)} providerLabel={providerSummaryLabel} clientIcon={<ProtocolIcon protocol={job.downstream_protocol} size={20} />} providerIcon={providerProtocol ? <ProtocolIcon protocol={providerProtocol} size={20} /> : undefined} selected={current === 'overview' ? 'overview' : node ?? 'overview'} states={states} viewerId={contentId} overviewDescription={`${statusLabel(job.status)} / ${spanLabel(total)}`} onSelect={select} />
      </div>
    }}>
      {current === 'overview'
        ? <UsageOverview detail={detail} total={total} now={now} artifacts={artifacts} onSelectSection={setSelected} onCopy={onCopy} />
        : node ? <UsageProtocolStage node={node} detail={detail} latestAttempt={latestAttempt} now={now} /> : null}
    </DetailWorkspace>
  </div>
}
