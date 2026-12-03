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
    return <EmptyState icon={<Layers3 size={24} />} title={`${node.title}未记录`} description={stage === 'image_request' ? '此任务未保存请求中间态。' : '此任务无结果中间态记录。'} />
  }
  return <ProtocolStageDocument stage={stage} className="m2-recorded-image-document">
    <CodeBlock title={stage === 'image_request' ? '请求中间态 JSON (ImageRequest)' : '响应中间态 JSON (ImageResult)'} value={document.body} format="json" />
  </ProtocolStageDocument>
}
