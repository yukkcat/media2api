import { Layers3 } from 'lucide-react'
import type { UsageContractDocument } from '@/shared/domain/usage'
import { CodeBlock } from './code-block'
import { EmptyState, ErrorState, LoadingState } from './feedback'
import { conversionNodes } from './protocol-conversion-flow'
import { ProtocolStageDocument } from './protocol-stage-document'
import './recorded-image-document.css'

/** Both viewers read the same persisted contract; previews never synthesize runtime evidence. */
export function RecordedImageDocument({ stage, document, pending, error, onRetry }: {
  stage: 'image_request' | 'image_result'
  document?: UsageContractDocument
  pending?: boolean
  error?: string
  onRetry?: () => void
}) {
  const node = conversionNodes[stage]
  if (!document) {
    if (pending) return <LoadingState label={`正在读取${node.title}…`} />
    if (error) return <ErrorState message={error} onRetry={onRetry} />
    return <EmptyState icon={<Layers3 size={24} />} title={`${node.title}未记录`} description={stage === 'image_request' ? '此任务没有保存图片请求中间态。' : '此任务尚无已保存的图片结果中间态；失败或较早的任务可能没有此记录。'} />
  }
  return <ProtocolStageDocument stage={stage} className="m2-recorded-image-document">
    <p>以下内容来自此任务实际保存的记录，已脱敏。</p>
    <CodeBlock title={stage === 'image_request' ? 'ImageRequest' : 'ImageResult'} value={document.body} />
    {document.truncated && <p>内容较长，展示已截断。</p>}
    <p>扩展载荷、厂商文件引用及认证信息已隐藏。</p>
  </ProtocolStageDocument>
}
