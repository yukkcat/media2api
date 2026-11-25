import { useCallback, useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react'
import type { DropPlacement } from './channel-order'
import type { Channel } from '@/shared/domain/channels'
import { createChannelDragVisual, type ChannelDragVisual, type ChannelDrop } from './channel-drag-visual'

type Pointer = { id: number; source: string; x: number; y: number; latestX: number; latestY: number; handle: HTMLButtonElement }

export function useChannelDrag(channels: Channel[], move: (source: string, target: string, placement: DropPlacement) => void) {
  const pointer = useRef<Pointer | null>(null)
  const visual = useRef<ChannelDragVisual | null>(null)
  const landing = useRef<ChannelDragVisual | null>(null)
  const frame = useRef(0)
  const lastFrame = useRef(0)
  const [drop, setDrop] = useState<ChannelDrop | null>(null)
  const [active, setActive] = useState<{ source: string; phase: 'dragging' | 'settling' } | null>(null)
  const [announcement, setAnnouncement] = useState('')

  const release = useCallback(() => {
    const current = pointer.current
    pointer.current = null
    cancelAnimationFrame(frame.current)
    frame.current = 0
    lastFrame.current = 0
    if (current?.handle.hasPointerCapture(current.id)) current.handle.releasePointerCapture(current.id)
  }, [])
  const dispose = useCallback(() => {
    release()
    visual.current?.destroy()
    landing.current?.destroy()
    visual.current = null
    landing.current = null
  }, [release])
  const cancel = useCallback(() => {
    dispose()
    setActive(null)
    setDrop(null)
  }, [dispose])
  useEffect(() => {
    window.addEventListener('blur', cancel)
    window.addEventListener('resize', cancel)
    return () => {
      window.removeEventListener('blur', cancel)
      window.removeEventListener('resize', cancel)
      dispose()
    }
  }, [cancel, dispose])
  // A filter/tenant change must not leave a detached card or captured pointer.
  const signature = channels.map(channel => channel.id).join(',')
  useEffect(() => { if (pointer.current) cancel() }, [signature, cancel])
  useLayoutEffect(() => {
    if (active?.phase !== 'settling') return
    const current = landing.current
    current?.land(() => {
      if (landing.current !== current) return
      landing.current = null
      setActive(null)
    })
  }, [active])

  function announce(source: string) { setAnnouncement(`已调整「${channels.find(channel => channel.id === source)?.name ?? '渠道'}」的位置。`) }
  function onPointerDown(event: PointerEvent<HTMLButtonElement>, source: string) {
    if (!event.isPrimary || event.button !== 0 || channels.length < 2) return
    cancel()
    event.currentTarget.setPointerCapture(event.pointerId)
    pointer.current = { id: event.pointerId, source, x: event.clientX, y: event.clientY, latestX: event.clientX, latestY: event.clientY, handle: event.currentTarget }
  }

  function renderFrame(time: number) {
    frame.current = 0
    const start = pointer.current
    const current = visual.current
    if (!start || !current) return
    const scrolled = current.scroll(start.latestX, start.latestY, lastFrame.current ? time - lastFrame.current : 16)
    lastFrame.current = time
    const next = current.update(start.latestX, start.latestY)
    setDrop(previous => previous?.target === next?.target && previous?.placement === next?.placement ? previous : next)
    if (scrolled) frame.current = requestAnimationFrame(renderFrame)
  }
  function onPointerMove(event: PointerEvent<HTMLButtonElement>) {
    const start = pointer.current
    if (!start || start.id !== event.pointerId) return
    start.latestX = event.clientX
    start.latestY = event.clientY
    if (!visual.current) {
      if (Math.hypot(event.clientX - start.x, event.clientY - start.y) < 5) return
      const item = start.handle.closest<HTMLElement>('[data-channel-id]')
      if (!item) { cancel(); return }
      visual.current = createChannelDragVisual(item, start.x, start.y)
      setActive({ source: start.source, phase: 'dragging' })
      setAnnouncement(`已提起「${channels.find(channel => channel.id === start.source)?.name ?? '渠道'}」，松开完成排序，按 Escape 取消。`)
    }
    if (!frame.current) frame.current = requestAnimationFrame(renderFrame)
  }
  function finish(commit: boolean) {
    const start = pointer.current
    const current = visual.current
    if (!start || !current) { cancel(); return }
    // The final pointer event may precede the next animation frame.
    const next = current.update(start.latestX, start.latestY)
    current.prepare()
    release()
    visual.current = null
    landing.current = current
    setDrop(null)
    setActive({ source: start.source, phase: 'settling' })
    if (commit && next) { move(next.source, next.target, next.placement); announce(next.source) }
    else setAnnouncement(commit ? '渠道顺序未改变。' : '已取消拖动，渠道顺序未改变。')
  }
  function onPointerUp(event: PointerEvent<HTMLButtonElement>) {
    if (pointer.current?.id !== event.pointerId) return
    pointer.current.latestX = event.clientX
    pointer.current.latestY = event.clientY
    finish(true)
  }
  function onPointerCancel(event: PointerEvent<HTMLButtonElement>) {
    if (pointer.current?.id === event.pointerId) cancel()
  }
  function onKeyDown(event: KeyboardEvent<HTMLButtonElement>, source: string) {
    if (event.key === 'Escape') { event.preventDefault(); finish(false); return }
    if (event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return
    event.preventDefault()
    cancel()
    const index = channels.findIndex(channel => channel.id === source)
    const target = channels[index + (event.key === 'ArrowUp' ? -1 : 1)]
    if (target) { move(source, target.id, event.key === 'ArrowUp' ? 'before' : 'after'); announce(source) }
  }
  return { drop, dragging: active?.source ?? null, announcement, onPointerDown, onPointerMove, onPointerUp, onPointerCancel, onKeyDown }
}
