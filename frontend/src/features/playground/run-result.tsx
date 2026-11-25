import { useMemo, useState, type ReactNode } from 'react'
import { Clipboard, Image as ImageIcon, LoaderCircle, Trash2 } from 'lucide-react'
import { Button, EmptyState, ErrorState } from '@/shared/ui'
import { StatusBadge } from '@/shared/components/primitives'
import { RefreshButton } from '@/shared/components/refresh-button'
import { failureClassLabel, providerLiabilityLabel, retryScopeLabel, type UsageArtifact, type UsageAttempt } from '@/shared/domain/usage'
import { OutputStorageDetails } from '@/shared/components/output-storage-details'
import { artifactImageSource } from './artifact-cache'
import type { Artifact } from './protocols'
import type { useTestRun } from './use-test-run'

type Props = {
  run: ReturnType<typeof useTestRun>
  protocolLabel: string
  onCopy: (value: string) => Promise<void>
  onClear: () => void
  onRefresh: () => void
  canRefresh: boolean
  diagnostic?: { pending: boolean; error: boolean; attempt?: UsageAttempt }
  outputArtifacts?: UsageArtifact[]
  children?: ReactNode
}

function ResultFacts({ items }: { items: { label: string; value: ReactNode }[] }) {
  return <dl className="m2-test-result-facts">{items.map(item => <div key={item.label}><dt>{item.label}</dt><dd>{item.value}</dd></div>)}</dl>
}

export function TestRunResult({ run, protocolLabel, onCopy, onClear, onRefresh, canRefresh, diagnostic, outputArtifacts, children }: Props) {
  const state = run.error ? 'error' : run.busy ? 'pending' : run.status === '已完成' ? 'ready' : 'idle'
  const status = state === 'ready' ? 'online' : state === 'error' ? 'error' : 'warning'
  const statusLabel = run.restoring ? '正在恢复记录' : run.busy ? '处理中' : run.status === '已完成' ? '成功' : run.status
  const emptyTitle = run.busy ? '正在等待图片结果' : run.error ? '本次运行尚未生成图片' : run.status === '已完成' ? '请求已完成，未返回图片' : '图片会显示在这里'
  const emptyDescription = run.busy ? '当前任务完成后自动更新。' : run.error ? '查看错误信息与上游调用诊断后重试。' : run.protocol ? '可以查看本次请求，或新建测试继续运行。' : '选择接入 Key、调用格式和模型后开始测试。'
  return <section className="m2-playground-panel m2-test-result" aria-label="运行结果">
    <header className="m2-playground-panel-heading"><h2>运行结果</h2><div className="m2-test-result-status">{run.hasRecord && <Button variant="quiet" size="sm" disabled={run.busy || run.restoring} onClick={onClear}><Trash2 size={14} />清空记录</Button>}<StatusBadge status={status}><span role="status">{run.busy && <LoaderCircle size={12} className="m2-spin" aria-hidden="true" />}{statusLabel}</span></StatusBadge>{run.canRefresh && <RefreshButton refreshing={run.busy} disabled={run.busy || run.restoring || !canRefresh} onClick={onRefresh} />}</div></header>
    <div className="m2-test-result-body">
      {run.busy && <p className="m2-request-preview-note">{run.status}</p>}
      {run.storageStatus === 'error' ? <ErrorState compact message="浏览器未能保存或读取运行记录，请检查存储空间和浏览器设置。" /> : run.hasRecord && <p className="m2-request-preview-note" aria-live="polite">{run.storageStatus === 'saving' ? '正在保存…' : run.storageStatus === 'saved' ? '已保存到此浏览器' : ''} · 保留当前 Key 最近一次运行</p>}
      {run.status === '等待继续' && !run.busy && <p className="m2-request-preview-note">{run.canRefresh ? '已恢复运行记录，点击刷新状态继续查询任务。' : '已恢复运行记录；可在使用日志中确认任务状态，页面不会自动重复提交。'}</p>}
      {run.protocol && <div className="m2-test-result-summary"><ResultFacts items={[
        { label: '调用协议', value: protocolLabel },
        { label: '模型', value: run.model },
        ...(run.jobID ? [{ label: '任务 ID', value: <span className="m2-test-job-id"><code>{run.jobID}</code><Button size="icon" variant="quiet" aria-label="复制任务 ID" onClick={() => void onCopy(run.jobID)}><Clipboard size={14} /></Button></span> }] : []),
      ]} /></div>}
      {run.error && <ErrorState compact message={run.error} />}
      {diagnostic && <FailureDiagnostic {...diagnostic} />}
      {run.artifacts.length ? <div className="m2-test-artifacts">{run.artifacts.map((artifact, index) => <ArtifactCard key={artifact.id ?? index} artifact={artifact} index={index} onCopy={onCopy} storage={artifact.id ? outputArtifacts?.find(item => item.id === artifact.id)?.storage : undefined} />)}</div> : <EmptyState icon={run.busy ? <LoaderCircle size={26} className="m2-spin" /> : <ImageIcon size={26} />} title={emptyTitle} description={emptyDescription} />}
    </div>
    {children && <div className="m2-test-result-footer">{children}</div>}
  </section>
}

function FailureDiagnostic({ pending, error, attempt }: NonNullable<Props['diagnostic']>) {
  return <section className="m2-test-failure-diagnostic" aria-label="上游调用诊断">
    <h3>上游调用诊断</h3>
    {pending ? <p>正在读取任务的渠道调用记录…</p>
      : error ? <p>管理端任务详情暂不可用，请稍后重试。</p>
        : attempt ? <>
          <ResultFacts items={[
            { label: '实际渠道', value: attempt.channel_name },
            { label: '上游协议 / 模型', value: `${attempt.protocol} · ${attempt.upstream_model_id}` },
            { label: '上游 HTTP 状态', value: attempt.upstream_status ? `HTTP ${attempt.upstream_status}` : '未记录' },
            { label: '失败类别', value: failureClassLabel(attempt.failure_class) },
            { label: '重试结论', value: retryScopeLabel(attempt.retry_scope) },
            { label: '费用责任', value: providerLiabilityLabel(attempt.provider_liability) },
          ]} />
          {(attempt.error_code || attempt.error_message) && <p className="m2-test-diagnostic-error"><strong>{attempt.error_code || '上游错误'}</strong>{attempt.error_message && <span>{attempt.error_message}</span>}</p>}
        </> : <p>任务记录中尚无渠道调用。当前错误来自 Media2API 请求入口或任务准备阶段。</p>}
  </section>
}

function ArtifactCard({ artifact, index, onCopy, storage }: { artifact: Artifact; index: number; onCopy: (value: string) => Promise<void>; storage?: UsageArtifact['storage'] }) {
  const src = useMemo(() => artifactImageSource(artifact), [artifact])
  const safeURL = artifactImageSource({ url: artifact.url })
  const [failedSource, setFailedSource] = useState('')
  const failed = !!src && failedSource === src
  const dimensions = artifact.width && artifact.height ? `${artifact.width} × ${artifact.height}` : ''
  const format = artifact.media_type ?? (artifact.b64_json ? 'image/*' : '')
  return <article className="m2-test-artifact">
    {src && !failed && <img src={src} alt={`生成结果 ${index + 1}`} loading="lazy" onError={() => setFailedSource(src)} />}
    {failed && <ErrorState compact message="图片链接已失效或暂时无法加载；运行记录仍然保留。" />}
    <div className="m2-test-artifact-caption"><div><strong>图片 {index + 1}</strong>{(dimensions || format) && <small>{[dimensions, format].filter(Boolean).join(' · ')}</small>}</div>{safeURL && <Button variant="quiet" size="icon" aria-label={`复制图片 ${index + 1} 链接`} onClick={() => void onCopy(safeURL)}><Clipboard size={14} /></Button>}</div>
    <OutputStorageDetails storage={storage} />
    {safeURL && !artifact.b64_json && <p className="m2-request-preview-note">已保留图片链接；未缓存图片数据时，链接过期后可能无法显示。</p>}
    {!src && <code>{artifact.id ?? '仅元数据'}</code>}
  </article>
}
