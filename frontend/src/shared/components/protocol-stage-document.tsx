import type { ReactNode } from 'react'
import { conversionNodes, type ConversionNodeId } from './protocol-conversion-flow'
import './protocol-stage-document.css'

/** Shared stage shell for persisted protocol traces and other stage viewers. */
export function ProtocolStageDocument({ stage, children, className = '' }: { stage: ConversionNodeId; children: ReactNode; className?: string }) {
  const node = conversionNodes[stage]
  return <div className={`m2-protocol-stage-document${className ? ` ${className}` : ''}`}>
    <p>{node.description}</p>
    {children}
  </div>
}
