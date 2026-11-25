import type { ReactNode } from 'react'
import { RefreshButton } from './refresh-button'
import './detail-record-toolbar.css'

export function DetailRecordToolbar({ children, refreshing, onRefresh }: { children?: ReactNode; refreshing: boolean; onRefresh?: () => void }) {
  return <div className="m2-detail-record-toolbar">
    {children ?? <span>服务端记录</span>}
    {onRefresh && <RefreshButton aria-label="刷新记录" refreshing={refreshing} onClick={onRefresh} />}
  </div>
}
