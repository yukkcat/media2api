import type { ReactNode } from 'react'
import { safeDocURL } from '@/shared/domain/plugin-documentation'
import { ReferenceLink } from './doc-primitives'

type Align = 'left' | 'center' | 'right'

function splitTableRow(line: string): string[] {
  const trimmed = line.trim().replace(/^\|/, '').replace(/\|$/, '')
  const cells: string[] = []
  let current = ''
  for (let index = 0; index < trimmed.length; index++) {
    if (trimmed[index] === '\\' && trimmed[index + 1] === '|') {
      current += '|'
      index++
    } else if (trimmed[index] === '|') {
      cells.push(current.trim())
      current = ''
    } else {
      current += trimmed[index]
    }
  }
  cells.push(current.trim())
  return cells
}

function parseTableAlignments(line: string, count: number): Align[] | null {
  if (!line.includes('|')) return null
  const cells = splitTableRow(line)
  if (cells.length !== count || count === 0) return null
  const result: Align[] = []
  for (const cell of cells) {
    if (!/^:?-{3,}:?$/.test(cell)) return null
    if (cell.startsWith(':') && cell.endsWith(':')) result.push('center')
    else if (cell.endsWith(':')) result.push('right')
    else result.push('left')
  }
  return result
}

const inlinePattern = /(`[^`\n]+`|\*\*[^*\n]+\*\*|\[[^\]\n]+\]\([^)\s]+\))/g

function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = []
  let cursor = 0
  let key = 0
  for (const match of text.matchAll(inlinePattern)) {
    const start = match.index ?? 0
    if (start > cursor) nodes.push(text.slice(cursor, start))
    const token = match[0]
    if (token.startsWith('`') && token.endsWith('`')) {
      nodes.push(<code key={key++}>{token.slice(1, -1)}</code>)
    } else if (token.startsWith('**') && token.endsWith('**')) {
      nodes.push(<strong key={key++}>{renderInline(token.slice(2, -2))}</strong>)
    } else if (token.startsWith('[')) {
      const divider = token.indexOf('](')
      const label = token.slice(1, divider)
      const url = token.slice(divider + 2, -1)
      if (safeDocURL(url)) nodes.push(<ReferenceLink key={key++} href={url}>{label}</ReferenceLink>)
      else nodes.push(label)
    }
    cursor = start + token.length
  }
  if (cursor < text.length) nodes.push(text.slice(cursor))
  return nodes
}

/**
 * Render declarative plugin Markdown without raw HTML injection. Supports
 * headings, GFM tables, callouts, bullet/ordered lists, code blocks, and safe HTTPS links.
 */
export function DocMarkdown({ markdown }: { markdown: string }) {
  const lines = markdown.replace(/\r\n/g, '\n').split('\n')
  const blocks: ReactNode[] = []
  let index = 0
  let blockKey = 0

  while (index < lines.length) {
    const raw = lines[index]
    const trimmed = raw.trim()
    if (!trimmed) {
      index++
      continue
    }
    if (/^-{3,}$/.test(trimmed)) {
      blocks.push(<hr key={blockKey++} />)
      index++
      continue
    }
    if (trimmed.startsWith('```')) {
      const codeLines: string[] = []
      index++
      while (index < lines.length && !lines[index].trim().startsWith('```')) {
        codeLines.push(lines[index])
        index++
      }
      if (index < lines.length) index++
      blocks.push(<pre key={blockKey++}><code>{codeLines.join('\n')}</code></pre>)
      continue
    }
    const headingMatch = /^(#{1,4})\s+(.+)$/.exec(trimmed)
    if (headingMatch) {
      const level = headingMatch[1].length
      const content = renderInline(headingMatch[2].trim())
      blocks.push(
        level <= 2 ? <h3 key={blockKey++}>{content}</h3>
          : <h4 key={blockKey++}>{content}</h4>,
      )
      index++
      continue
    }
    if (trimmed.includes('|') && index + 1 < lines.length) {
      const headers = splitTableRow(trimmed)
      const alignments = parseTableAlignments(lines[index + 1], headers.length)
      if (alignments) {
        index += 2
        const rows: string[][] = []
        while (index < lines.length && lines[index].trim().includes('|')) {
          const cells = splitTableRow(lines[index])
          const normalized = Array.from({ length: headers.length }, (_, col) => cells[col] ?? '')
          rows.push(normalized)
          index++
        }
        blocks.push(
          <div key={blockKey++} className="m2-plugin-md-table-wrap">
            <table className="m2-plugin-md-table">
              <thead>
                <tr>{headers.map((header, col) => <th key={col} style={{ textAlign: alignments[col] }}>{renderInline(header)}</th>)}</tr>
              </thead>
              <tbody>
                {rows.map((row, rowIndex) => (
                  <tr key={rowIndex}>{row.map((cell, col) => <td key={col} style={{ textAlign: alignments[col] }}>{renderInline(cell)}</td>)}</tr>
                ))}
              </tbody>
            </table>
          </div>,
        )
        continue
      }
    }
    if (trimmed.startsWith('>')) {
      const quoteLines: string[] = []
      while (index < lines.length && lines[index].trim().startsWith('>')) {
        quoteLines.push(lines[index].trim().replace(/^>\s?/, ''))
        index++
      }
      blocks.push(<blockquote key={blockKey++}>{renderInline(quoteLines.join(' '))}</blockquote>)
      continue
    }
    if (/^[-*]\s+/.test(trimmed)) {
      const items: string[] = []
      while (index < lines.length && /^[-*]\s+/.test(lines[index].trim())) {
        items.push(lines[index].trim().replace(/^[-*]\s+/, ''))
        index++
      }
      blocks.push(<ul key={blockKey++}>{items.map((item, itemIndex) => <li key={itemIndex}>{renderInline(item)}</li>)}</ul>)
      continue
    }
    if (/^\d+\.\s+/.test(trimmed)) {
      const items: string[] = []
      while (index < lines.length && /^\d+\.\s+/.test(lines[index].trim())) {
        items.push(lines[index].trim().replace(/^\d+\.\s+/, ''))
        index++
      }
      blocks.push(<ol key={blockKey++}>{items.map((item, itemIndex) => <li key={itemIndex}>{renderInline(item)}</li>)}</ol>)
      continue
    }
    const paragraph: string[] = []
    while (
      index < lines.length
      && lines[index].trim() !== ''
      && !/^(#{1,4}\s+|```|-{3,}$|>|[-*]\s+|\d+\.\s+)/.test(lines[index].trim())
      && !(lines[index].trim().includes('|') && index + 1 < lines.length && parseTableAlignments(lines[index + 1], splitTableRow(lines[index]).length))
    ) {
      paragraph.push(lines[index].trim())
      index++
    }
    blocks.push(<p key={blockKey++}>{renderInline(paragraph.join(' '))}</p>)
  }

  return <article className="m2-plugin-markdown">{blocks}</article>
}
