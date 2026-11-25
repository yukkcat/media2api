import type { DropPlacement } from './channel-order'

export type ChannelDrop = { source: string; target: string; placement: DropPlacement }

const duration = 180
const easing = 'cubic-bezier(.16,1,.3,1)'

// Keep a floating copy under the pointer while the table rows make space.
export function createChannelDragVisual(source: HTMLElement, startX: number, startY: number) {
  const body = source.parentElement!
  const bounds = source.getBoundingClientRect()
  const cardMode = source.tagName !== 'TR'
  const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches
  const rows = [...body.children].filter((node): node is HTMLElement => node instanceof HTMLElement && node.hasAttribute('data-channel-id')).map(node => {
    const rect = node.getBoundingClientRect()
    return { node, id: node.dataset.channelId!, top: rect.top, left: rect.left, width: rect.width, height: rect.height,
      transform: node.style.transform, transition: node.style.transition, willChange: node.style.willChange }
  })
  const sourceIndex = rows.findIndex(row => row.node === source)
  const preview = document.createElement('div')
  preview.className = `m2-channel-browser m2-channel-drag-preview${cardMode ? ' m2-channel-drag-preview--card' : ''}`
  preview.setAttribute('aria-hidden', 'true')
  preview.inert = true
  preview.style.width = `${bounds.width}px`
  preview.style.height = `${bounds.height}px`
  preview.style.boxSizing = 'border-box'
  const clone = source.cloneNode(true) as HTMLElement
  clone.classList.remove('m2-channel-row', 'is-dragging', 'is-selected')
  clone.classList.add('m2-channel-drag-copy')
  clone.removeAttribute('data-channel-id')
  clone.removeAttribute('data-drop-placement')
  clone.querySelectorAll('[id]').forEach(element => element.removeAttribute('id'))
  if (source.tagName === 'TR') {
    const properties = ['display', 'width', 'height', 'min-height', 'padding', 'border-width', 'border-style', 'border-color', 'border-radius', 'background-color', 'grid-template-columns', 'grid-column', 'grid-row', 'gap', 'align-items', 'align-self', 'justify-self', 'text-align', 'box-shadow']
    const originals = [source, ...(source as HTMLTableRowElement).cells]
    const copies = [clone, ...(clone as HTMLTableRowElement).cells]
    originals.forEach((node, index) => {
      const style = getComputedStyle(node)
      properties.forEach(property => copies[index].style.setProperty(property, style.getPropertyValue(property)))
    })
  }
  clone.style.transform = 'none'
  clone.style.transition = 'none'
  clone.style.boxSizing = 'border-box'
  if (source.tagName === 'TR') {
    const tableWrap = document.createElement('div')
    tableWrap.className = 'm2-resource-table m2-channel-resource-table'
    const table = document.createElement('table')
    table.className = 'm2-table'
    const tbody = document.createElement('tbody')
    tbody.append(clone)
    table.append(tbody)
    tableWrap.append(table)
    preview.append(tableWrap)
  } else {
    clone.style.width = '100%'
    clone.style.height = 'auto'
    clone.style.minHeight = '0'
    preview.append(clone)
  }
  document.body.append(preview)
  document.body.setAttribute('data-channel-dragging', '')
  const animations: Animation[] = []
  let index = sourceIndex
  let destroyed = false
  let before = new Map<HTMLElement, DOMRect>()
  const scrollParent = (() => {
    for (let node: HTMLElement | null = body; node; node = node.parentElement) {
      if (/(auto|scroll)/.test(getComputedStyle(node).overflowY) && node.scrollHeight > node.clientHeight + 1) return node
    }
    return document.scrollingElement as HTMLElement
  })()
  rows.forEach(row => {
    row.node.style.transition = reduced ? 'none' : `transform ${duration}ms ${easing}`
    row.node.style.willChange = 'transform'
  })

  function restore() {
    rows.forEach(row => {
      row.node.style.transition = 'none'
      row.node.style.transform = row.transform
      row.node.style.willChange = row.willChange
    })
  }

  function arrange(nextIndex: number) {
    if (index === nextIndex) return
    index = nextIndex
    // `nextIndex` is a position in the list with the source removed. Reinsert
    // it there, then map the result onto the original visual slots.
    const ordered = rows.filter(row => row.node !== source)
    ordered.splice(nextIndex, 0, rows[sourceIndex])
    ordered.forEach((row, slot) => {
      const destination = rows[slot]
      row.node.style.transform = `translate3d(${destination.left - row.left}px,${destination.top - row.top}px,0)`
    })
  }

  function insertionIndex(x: number, y: number): number {
    const candidates = rows.filter(row => row.node !== source)
    if (!candidates.length) return 0
    const positions = candidates.map((item, index) => {
      const rect = item.node.getBoundingClientRect()
      const transform = getComputedStyle(item.node).transform
      const matrix = transform === 'none' ? null : new DOMMatrixReadOnly(transform)
      return { ...item, index, slotTop: rect.top - (matrix?.m42 ?? 0), slotLeft: rect.left - (matrix?.m41 ?? 0) }
    })
    const groups: typeof positions[] = []
    positions.forEach(item => {
      let group = groups.find(items => Math.abs(items[0].slotTop - item.slotTop) < 8)
      if (!group) { group = []; groups.push(group) }
      group.push(item)
    })
    groups.forEach(group => group.sort((a, b) => a.slotLeft - b.slotLeft))
    groups.sort((a, b) => a[0].slotTop - b[0].slotTop)
    // The preview follows the pointer with the original handle offset, so
    // hit-test its center to keep the visible card aligned with the target.
    const centerX = bounds.left + x - startX + bounds.width / 2
    const centerY = bounds.top + y - startY - 4 + bounds.height / 2
    if (groups.every(group => group.length === 1)) {
      const index = positions.findIndex(item => centerY < item.slotTop + item.height / 2)
      return index < 0 ? candidates.length : index
    }
    for (const group of groups) {
      const top = Math.min(...group.map(item => item.slotTop))
      const bottom = Math.max(...group.map(item => item.slotTop + item.height))
      if (centerY < top) return group[0].index
      if (centerY <= bottom) {
        const column = group.findIndex(item => centerX < item.slotLeft + item.width / 2)
        return column < 0 ? group[group.length - 1].index + 1 : group[column].index
      }
    }
    return candidates.length
  }

  function update(x: number, y: number): ChannelDrop | null {
    const left = Math.max(8, Math.min(window.innerWidth - bounds.width - 8, bounds.left + x - startX))
    const top = Math.max(8, Math.min(window.innerHeight - bounds.height - 8, bounds.top + y - startY - 4))
    preview.style.transform = `translate3d(${left}px,${top}px,0)`
    const current = body.getBoundingClientRect()
    const valid = cardMode
      ? x >= current.left && x <= current.right && y >= current.top && y <= current.bottom
      : x >= current.left - 24 && x <= current.right + 24 && y >= current.top - 32 && y <= current.bottom + 32
    preview.dataset.dropValid = String(valid)
    if (!valid) { arrange(sourceIndex); return null }
    const others = rows.filter(row => row.node !== source)
    const nextIndex = insertionIndex(x, y)
    arrange(nextIndex)
    if (nextIndex === sourceIndex || !others.length) return null
    if (nextIndex < others.length) return { source: rows[sourceIndex].id, target: others[nextIndex].id, placement: 'before' }
    return { source: rows[sourceIndex].id, target: others[others.length - 1].id, placement: 'after' }
  }

  function scroll(x: number, y: number, elapsed: number) {
    const area = body.getBoundingClientRect()
    if (x < area.left - 24 || x > area.right + 24) return false
    const documentScroll = scrollParent === document.scrollingElement
    const viewport = documentScroll ? { top: 64, bottom: window.innerHeight } : scrollParent.getBoundingClientRect()
    const edge = 56
    const proximity = y < viewport.top + edge ? -Math.min(1, Math.max(0, (viewport.top + edge - y) / edge))
      : Math.min(1, Math.max(0, (y - viewport.bottom + edge) / edge))
    if (!proximity) return false
    const previous = scrollParent.scrollTop
    scrollParent.scrollTop += proximity * Math.abs(proximity) * .7 * Math.min(elapsed, 32)
    return previous !== scrollParent.scrollTop
  }

  function prepare() {
    before = new Map(rows.map(row => [row.node, row.node.getBoundingClientRect()]))
    restore()
  }

  function destroy() {
    if (destroyed) return
    destroyed = true
    animations.forEach(animation => animation.cancel())
    restore()
    rows.forEach(row => { row.node.style.transition = row.transition })
    preview.remove()
    document.body.removeAttribute('data-channel-dragging')
  }

  function land(done: () => void) {
    if (destroyed) return
    const destination = source.getBoundingClientRect()
    if (reduced) { destroy(); done(); return }
    rows.forEach(row => {
      if (row.node === source) return
      const oldBounds = before.get(row.node) ?? row.node.getBoundingClientRect()
      const newBounds = row.node.getBoundingClientRect()
      const offsetX = oldBounds.left - newBounds.left
      const offsetY = oldBounds.top - newBounds.top
      if (Math.abs(offsetX) > .5 || Math.abs(offsetY) > .5) animations.push(row.node.animate([{ transform: `translate3d(${offsetX}px,${offsetY}px,0)` }, { transform: row.transform || 'none' }], { duration, easing }))
    })
    const landing = preview.animate([
      { transform: preview.style.transform, opacity: 1 },
      { transform: `translate3d(${destination.left}px,${destination.top}px,0)`, opacity: 1 },
    ], { duration, easing, fill: 'forwards' })
    animations.push(landing)
    void landing.finished.then(() => { if (!destroyed) { destroy(); done() } }, () => {})
  }

  update(startX, startY)
  return { update, scroll, prepare, land, destroy }
}

export type ChannelDragVisual = ReturnType<typeof createChannelDragVisual>
