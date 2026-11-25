import { useState } from 'react'
import { ExternalLink } from 'lucide-react'
import { CopyCodeButton } from '@/shared/components/code-block'
import { Select } from '@/shared/components/select'
import { ViewToggle } from '@/shared/components/view-toggle'
import { exampleLanguages, type ExampleLanguage } from './example-request'
import { safeDocURL } from '@/shared/domain/plugin-documentation'

export { CodeBlock as ExampleCode } from '@/shared/components/code-block'

export function ReferenceLink({ href, children }: { href: string; children: string }) {
  if (!safeDocURL(href)) return <span>{children}</span>
  return <a className="m2-plugin-reference" href={href} target="_blank" rel="noreferrer noopener"><span>{children}<ExternalLink size={13} aria-hidden="true" /></span></a>
}

export function ExampleExchange({ request, response, language, onLanguageChange, requestNote, responseNote }: {
  request: string; response: string; language: ExampleLanguage; onLanguageChange: (value: ExampleLanguage) => void
  requestNote: string; responseNote: string
}) {
  const [view, setView] = useState('request')
  const title = view === 'request' ? '请求示例' : '返回示例'
  const value = view === 'request' ? request : response
  const codeLabel = view === 'request' ? '请求代码' : '返回 JSON'
  const note = view === 'request' ? requestNote : responseNote
  return <div className="m2-plugin-code">
    <div className="m2-plugin-code-head">
      <ViewToggle value={view} onChange={setView} options={[{ value: 'request', label: '请求示例' }, { value: 'response', label: '返回示例' }]} ariaLabel="请求与返回示例" />
      <div className="m2-plugin-code-actions">
        {view === 'request'
          ? <Select className="m2-plugin-code-language" value={language} onValueChange={value => onLanguageChange(value as ExampleLanguage)} options={[...exampleLanguages]} aria-label="示例语言" />
          : <span className="m2-plugin-code-format">JSON 示例</span>}
        <CopyCodeButton key={value} title={title} value={value} />
      </div>
    </div>
    <div className="m2-plugin-code-panel">
      <pre tabIndex={0} aria-label={codeLabel}><code>{value}</code></pre>
      <p className="m2-plugin-code-note">{note}</p>
    </div>
  </div>
}
