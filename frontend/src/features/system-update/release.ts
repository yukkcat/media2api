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

type ParsedSemver = { major: number; minor: number; patch: number; prerelease: string[] }

function parseSemver(value: string): ParsedSemver | null {
  const match = String(value || '').trim().match(/^v?(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z.-]+)?$/)
  if (!match) return null
  return {
    major: Number(match[1]),
    minor: Number(match[2]),
    patch: Number(match[3]),
    prerelease: match[4] ? match[4].split('.') : [],
  }
}

export function compareReleaseVersions(left: string, right: string): number | null {
  const a = parseSemver(left)
  const b = parseSemver(right)
  if (!a || !b) return null
  for (const [x, y] of [[a.major, b.major], [a.minor, b.minor], [a.patch, b.patch]] as const) {
    if (x < y) return -1
    if (x > y) return 1
  }
  if (!a.prerelease.length || !b.prerelease.length) {
    if (a.prerelease.length === b.prerelease.length) return 0
    return a.prerelease.length === 0 ? 1 : -1
  }
  const limit = Math.min(a.prerelease.length, b.prerelease.length)
  for (let i = 0; i < limit; i += 1) {
    const ap = a.prerelease[i] ?? ''
    const bp = b.prerelease[i] ?? ''
    const aNum = /^\d+$/.test(ap)
    const bNum = /^\d+$/.test(bp)
    if (aNum && bNum) {
      const an = Number(ap)
      const bn = Number(bp)
      if (an < bn) return -1
      if (an > bn) return 1
    } else if (aNum !== bNum) {
      return aNum ? -1 : 1
    } else if (ap !== bp) {
      return ap < bp ? -1 : 1
    }
  }
  if (a.prerelease.length < b.prerelease.length) return -1
  if (a.prerelease.length > b.prerelease.length) return 1
  return 0
}
