export type ReleaseItem = { type: string; content: string }

export type ReleaseInfo = {
  version: string
  date: string
  items: ReleaseItem[]
}

function parseItem(line: string): ReleaseItem | null {
  const match = line.trim().match(/^[-*+]\s+(?:\[([^\]\n]+)]\s+)?(.+)$/)
  return match ? { type: match[1]?.trim() || '更新', content: match[2].trim() } : null
}

function parseItems(lines: string[]): ReleaseItem[] {
  const items: ReleaseItem[] = []
  for (const rawLine of lines) {
    const line = rawLine.trim()
    const item = parseItem(line)
    if (item) {
      items.push(item)
      continue
    }
    if (line && items.length && !line.startsWith('#') && !line.startsWith('>')) {
      items[items.length - 1].content += ` ${line}`
    }
  }
  if (!items.length) {
    const summary = lines.map(line => line.trim()).filter(Boolean).join(' ')
    if (summary) items.push({ type: '说明', content: summary })
  }
  return items
}

export function parseReleaseNotes(content: string): ReleaseInfo[] {
  const source = String(content || '').trim()
  const entries = source
    .split(/^##\s+/m)
    .slice(1)
    .map(block => {
      const [heading = '', ...lines] = block.trim().split('\n')
      const match = heading.trim().match(/^(.+?)\s+-\s+(.+)$/)
      return {
        version: (match?.[1] || heading).trim(),
        date: (match?.[2] || '').trim(),
        items: parseItems(lines),
      }
    })
    .filter(entry => entry.version && entry.items.length)
  if (entries.length || !source) return entries
  const items = parseItems(source.split('\n'))
  return items.length ? [{ version: '更新', date: '', items }] : []
}

export function splitInlineCode(value: string): Array<{ kind: 'text' | 'code'; content: string }> {
  const source = String(value || '')
  const segments: Array<{ kind: 'text' | 'code'; content: string }> = []
  const pattern = /`([^`\n]+)`/g
  let cursor = 0
  for (const match of source.matchAll(pattern)) {
    const index = match.index ?? 0
    if (index > cursor) segments.push({ kind: 'text', content: source.slice(cursor, index) })
    segments.push({ kind: 'code', content: match[1] })
    cursor = index + match[0].length
  }
  if (cursor < source.length) segments.push({ kind: 'text', content: source.slice(cursor) })
  return segments.length ? segments : [{ kind: 'text', content: source }]
}
