import { HoverDetails } from './hover-details'
import { HoverSummary } from './hover-summary'
import { StatusBadge } from './primitives'
import { formatUsageDate, type OutputStorage } from '@/shared/domain/usage'
import './output-storage-details.css'

/** One result-storage indicator shared by logs, the gallery and test runs. */
export function OutputStorageDetails({ storage, className = '' }: { storage?: OutputStorage; className?: string }) {
  if (!storage) return null
  const expired = Date.parse(storage.expires_at) <= Date.now()
  const label = expired ? '临时结果已到期' : '限时保存'
  return <div className={`m2-output-storage ${className}`.trim()}>
    <HoverDetails label={`结果保存详情：${label}`} trigger={<StatusBadge status={expired ? 'offline' : 'online'}>{label}</StatusBadge>}>
      <HoverSummary title="结果保存" rows={[['结果到期', formatUsageDate(storage.expires_at)]]} note="文件到期后将清理。" />
    </HoverDetails>
  </div>
}
