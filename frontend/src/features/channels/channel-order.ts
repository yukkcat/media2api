import { useEffect, useMemo, useState } from 'react'

export type DropPlacement = 'before' | 'after'

export function readChannelOrder(value: string | null): string[] {
  try {
    const parsed: unknown = JSON.parse(value ?? '[]')
    return Array.isArray(parsed) ? [...new Set(parsed.filter((id): id is string => typeof id === 'string' && /^chn_[0-9A-HJKMNP-TV-Z]{26}$/.test(id)))] : []
  } catch { return [] }
}

// Keep unloaded IDs: filtering and pagination must never erase a saved position.
export function appendChannelOrder(saved: string[], ids: string[]): string[] {
  return [...new Set([...saved, ...ids])]
}

export function moveChannelOrder(order: string[], source: string, target: string, placement: DropPlacement): string[] {
  if (source === target || !order.includes(source) || !order.includes(target)) return order
  const next = order.filter(id => id !== source)
  next.splice(next.indexOf(target) + (placement === 'after' ? 1 : 0), 0, source)
  return next.every((id, index) => id === order[index]) ? order : next
}

function storedOrder(key: string): string[] {
  try { return readChannelOrder(localStorage.getItem(key)) } catch { return [] }
}

export function useChannelOrder<T extends { id: string }>(tenantID: string, entries: T[]) {
  const key = `media2api.channel-order.${tenantID}`
  const [saved, setSaved] = useState(() => ({ key, ids: storedOrder(key) }))
  // Reset scope before rendering another tenant, without exposing its ordering.
  const current = saved.key === key ? saved : { key, ids: storedOrder(key) }
  if (saved.key !== key) setSaved(current)
  const order = useMemo(() => appendChannelOrder(current.ids, entries.map(entry => entry.id)), [current.ids, entries])
  useEffect(() => {
    if (order.length !== current.ids.length) setSaved({ key, ids: order })
  }, [key, order, current.ids.length])
  useEffect(() => {
    if (saved.key === key && saved.ids.length) {
      try { localStorage.setItem(key, JSON.stringify(saved.ids)) } catch { /* A manual move reports persistence failure. */ }
    }
  }, [key, saved])
  const positions = new Map(order.map((id, index) => [id, index]))
  const ordered = [...entries].sort((a, b) => positions.get(a.id)! - positions.get(b.id)!)
  function move(source: string, target: string, placement: DropPlacement): boolean {
    const next = moveChannelOrder(order, source, target, placement)
    if (next === order) return true
    setSaved({ key, ids: next })
    try { localStorage.setItem(key, JSON.stringify(next)); return true } catch { return false }
  }
  return { ordered, move }
}
