import { useState } from 'react'
import { Check, Copy } from 'lucide-react'
import { formatJSONText } from '@/shared/domain/json-format'
import { Button } from './primitives'
import './code-block.css'

type CodeProps = { title: string; value: string; format?: 'json' }

export function CopyCodeButton({ title, value }: CodeProps) {
  const [copied, setCopied] = useState(false)
  const [error, setError] = useState('')
  async function copy() {
    try { await navigator.clipboard.writeText(value); setCopied(true); setError('') }
    catch { setCopied(false); setError('复制失败，请选中代码手动复制。') }
  }
  return <span className="m2-plugin-copy">
    <Button type="button" variant="quiet" size="icon" onClick={() => void copy()} aria-label={'复制' + title} title={copied ? '已复制' : '复制' + title}>{copied ? <Check size={14} aria-hidden="true" /> : <Copy size={14} aria-hidden="true" />}</Button>
    {error && <span className="m2-plugin-copy-error" role="alert">{error}</span>}
    <span className="sr-only" role="status">{copied ? title + '已复制' : ''}</span>
  </span>
}

export function CodeBlock({ title, value, format }: CodeProps) {
  const displayValue = format === 'json' ? formatJSONText(value) : value
  return <div className="m2-plugin-code">
    <div className="m2-plugin-code-head"><h4>{title}</h4><CopyCodeButton key={displayValue} title={title} value={displayValue} /></div>
    <pre tabIndex={0} aria-label={title}><code>{displayValue}</code></pre>
  </div>
}
