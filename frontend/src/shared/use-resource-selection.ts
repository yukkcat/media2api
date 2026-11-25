import { useState } from 'react'

/** Selection only resolves against loaded records; the header selects visible rows. */
export function useResourceSelection(ids: string[], visibleIDs: string[]) {
  const [selected, setSelected] = useState<Set<string>>(() => new Set())
  const known = new Set(ids)
  const selectedIDs = new Set([...selected].filter(id => known.has(id)))
  const visibleCount = visibleIDs.filter(id => selectedIDs.has(id)).length
  return {
    selectedIDs,
    count: selectedIDs.size,
    hiddenCount: selectedIDs.size - visibleCount,
    all: visibleIDs.length > 0 && visibleCount === visibleIDs.length,
    some: visibleCount > 0 && visibleCount < visibleIDs.length,
    toggle(id: string, checked: boolean) { setSelected(current => { const next = new Set(current); if (checked) next.add(id); else next.delete(id); return next }) },
    toggleVisible(checked: boolean, targetIDs = visibleIDs) { setSelected(current => { const next = new Set(current); for (const id of targetIDs) { if (checked) next.add(id); else next.delete(id) } return next }) },
    clear() { setSelected(new Set()) },
    retain(ids: string[]) { setSelected(new Set(ids)) },
  }
}
