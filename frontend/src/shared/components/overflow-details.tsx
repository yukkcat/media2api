import { useCallback, useLayoutEffect, useState, type ReactElement } from 'react'
import { HoverDetails } from './hover-details'

const measurements = new Map<HTMLElement, Set<() => void>>()
let resizeObserver: ResizeObserver | undefined

/** Share resize observation across dense tables instead of allocating one per cell. */
function observeOverflow(element: HTMLElement, measure: () => void): () => void {
  let listeners = measurements.get(element)
  if (!listeners) {
    listeners = new Set()
    measurements.set(element, listeners)
    if (!resizeObserver && typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver(entries => {
        for (const entry of entries) {
          for (const callback of measurements.get(entry.target as HTMLElement) ?? []) callback()
        }
      })
    }
    resizeObserver?.observe(element)
  }
  listeners.add(measure)
  return () => {
    const current = measurements.get(element)
    current?.delete(measure)
    if (!current?.size) {
      measurements.delete(element)
      resizeObserver?.unobserve(element)
    }
  }
}

/** Show full text only when the attached element is visually truncated. */
export function OverflowDetails({ label, children, focusable = true, overflowTarget, hoverOnly = true }: { label: string; children: ReactElement; focusable?: boolean; overflowTarget?: string; hoverOnly?: boolean }) {
  const [measureElement, setMeasureElement] = useState<HTMLElement | null>(null)
  const [overflowing, setOverflowing] = useState(false)
  const measure = useCallback(() => {
    if (!measureElement) {
      setOverflowing(false)
      return
    }
    setOverflowing(measureElement.scrollWidth > measureElement.clientWidth || measureElement.scrollHeight > measureElement.clientHeight)
  }, [measureElement])

  useLayoutEffect(() => {
    if (!measureElement) return
    measure()
    return observeOverflow(measureElement, measure)
  }, [measureElement, measure, label])

  const captureElement = useCallback((node: HTMLElement | null) => {
    if (!node) {
      setMeasureElement(null)
      return
    }
    setMeasureElement(overflowTarget ? node.querySelector<HTMLElement>(overflowTarget) ?? node : node)
  }, [overflowTarget])
  return <HoverDetails
    label={label}
    asChild
    enabled={overflowing}
    hoverOnly={hoverOnly}
    focusable={focusable}
    onTriggerRef={captureElement}
    trigger={children}
  >{label}</HoverDetails>
}

