import type { ReactNode } from 'react'
import type { ConversionNodeId } from './protocol-conversion-flow'
import './protocol-stage-document.css'

/** Shared stage shell for persisted protocol traces and other stage viewers. */
export function ProtocolStageDocument({ children, className = '' }: { stage: ConversionNodeId; children: ReactNode; className?: string }) {
  return <div className={`m2-protocol-stage-document${className ? ` ${className}` : ''}`}>
    {children}
  </div>
}
