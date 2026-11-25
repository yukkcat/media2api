import { cloneElement, isValidElement, useCallback, useEffect, useId, useRef, useState, type FocusEvent, type MouseEvent, type PointerEvent, type ReactElement, type ReactNode, type Ref } from 'react'
import * as Popover from '@radix-ui/react-popover'
import './hover-details.css'

type HoverDetailsProps = {
  label: string
  trigger: ReactNode
  children: ReactNode
  className?: string
  /** Attach to an existing element instead of creating a trigger button. */
  asChild?: boolean
  /** Disable the attached trigger without changing its element or layout. */
  enabled?: boolean
  /** Keep click behavior on the attached element and open only on hover/focus. */
  hoverOnly?: boolean
  /** Make a non-interactive attached element keyboard-focusable. */
  focusable?: boolean
  /** Observe the DOM element used as the attached trigger. */
  onTriggerRef?: (node: HTMLElement | null) => void
}

type AttachedTriggerProps = {
  ref?: Ref<HTMLElement>
  className?: string
  tabIndex?: number
  'aria-label'?: string
  'aria-expanded'?: boolean
  'aria-controls'?: string
  'aria-describedby'?: string
  onPointerEnter?: (event: PointerEvent<HTMLElement>) => void
  onPointerLeave?: (event: PointerEvent<HTMLElement>) => void
  onPointerDown?: (event: PointerEvent<HTMLElement>) => void
  onPointerCancel?: (event: PointerEvent<HTMLElement>) => void
  onFocus?: (event: FocusEvent<HTMLElement>) => void
  onBlur?: (event: FocusEvent<HTMLElement>) => void
  onClick?: (event: MouseEvent<HTMLElement>) => void
}

function combineHandlers<E extends { defaultPrevented: boolean }>(first: ((event: E) => void) | undefined, second: (event: E) => void) {
  return (event: E) => {
    first?.(event)
    if (!event.defaultPrevented) second(event)
  }
}

/** Compact, non-interactive details available to mouse, keyboard and touch. */
export function HoverDetails({ label, trigger, children, className = '', asChild = false, enabled = true, hoverOnly = false, focusable = false, onTriggerRef }: HoverDetailsProps) {
  const [open, setOpen] = useState(false)
  const [portalContainer, setPortalContainer] = useState<HTMLElement>()
  const triggerRef = useRef<HTMLElement | null>(null)
  const closeTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const keyboardFocused = useRef(false)
  const pointerFocus = useRef(false)
  const contentId = useId()

  const captureTrigger = useCallback((node: HTMLElement | null) => {
    triggerRef.current = node
  }, [])

  const attachTrigger = useCallback((node: HTMLElement | null) => {
    captureTrigger(node)
    onTriggerRef?.(node)
  }, [captureTrigger, onTriggerRef])

  useEffect(() => () => clearTimeout(closeTimer.current), [])

  useEffect(() => {
    if (!enabled) {
      clearTimeout(closeTimer.current)
      setOpen(false)
    }
  }, [enabled])

  function changeOpen(next: boolean) {
    clearTimeout(closeTimer.current)
    if (next) {
      // Resolve the themed portal only when a popover actually opens. Dense
      // tables may mount hundreds of inert triggers that never need a portal.
      setPortalContainer(triggerRef.current?.closest<HTMLElement>('.m2-main') ?? undefined)
    }
    setOpen(next)
  }

  function scheduleClose() {
    clearTimeout(closeTimer.current)
    if (!keyboardFocused.current) closeTimer.current = setTimeout(() => setOpen(false), 150)
  }

  const attachedTrigger = asChild && isValidElement(trigger)
    ? trigger as ReactElement<AttachedTriggerProps>
    : null

  const attachedElement = attachedTrigger
    ? cloneElement(attachedTrigger, {
      ref: attachTrigger,
      className: [attachedTrigger.props.className, className].filter(Boolean).join(' ') || undefined,
      'aria-label': enabled ? attachedTrigger.props['aria-label'] ?? label : attachedTrigger.props['aria-label'],
      'aria-expanded': enabled ? attachedTrigger.props['aria-expanded'] ?? open : attachedTrigger.props['aria-expanded'],
      'aria-controls': enabled && open ? [attachedTrigger.props['aria-controls'], contentId].filter(Boolean).join(' ') : attachedTrigger.props['aria-controls'],
      'aria-describedby': enabled && open ? [attachedTrigger.props['aria-describedby'], contentId].filter(Boolean).join(' ') : attachedTrigger.props['aria-describedby'],
      tabIndex: enabled && focusable && attachedTrigger.props.tabIndex === undefined ? 0 : attachedTrigger.props.tabIndex,
      onPointerEnter: enabled ? combineHandlers(attachedTrigger.props.onPointerEnter, event => { if (event.pointerType === 'mouse') changeOpen(true) }) : attachedTrigger.props.onPointerEnter,
      onPointerLeave: enabled ? combineHandlers(attachedTrigger.props.onPointerLeave, event => { if (event.pointerType === 'mouse') scheduleClose() }) : attachedTrigger.props.onPointerLeave,
      onPointerDown: combineHandlers(attachedTrigger.props.onPointerDown, () => { pointerFocus.current = true; keyboardFocused.current = false }),
      onPointerCancel: combineHandlers(attachedTrigger.props.onPointerCancel, () => { pointerFocus.current = false }),
      onFocus: enabled ? combineHandlers(attachedTrigger.props.onFocus, () => {
        if (pointerFocus.current) return
        keyboardFocused.current = true
        changeOpen(true)
      }) : attachedTrigger.props.onFocus,
      onBlur: enabled ? combineHandlers(attachedTrigger.props.onBlur, () => { keyboardFocused.current = false; pointerFocus.current = false; scheduleClose() }) : attachedTrigger.props.onBlur,
      onClick: enabled ? combineHandlers(attachedTrigger.props.onClick, () => {
        if (!hoverOnly) changeOpen(!open)
        pointerFocus.current = false
      }) : attachedTrigger.props.onClick,
    })
    : null

  // Overflow details are disabled for most table cells. Keep those cells out
  // of Radix's popover tree until measurement confirms there is something to
  // reveal; dense lists can otherwise mount hundreds of inert popovers.
  if (!enabled && attachedElement) return attachedElement

  return <Popover.Root open={open} onOpenChange={changeOpen}>
    <Popover.Anchor asChild>
      {attachedElement ?? <button
        ref={captureTrigger}
        type="button"
        className={`m2-hover-details-trigger ${className}`.trim()}
        aria-label={label}
        aria-expanded={open}
        aria-controls={open ? contentId : undefined}
        aria-describedby={open ? contentId : undefined}
        onPointerEnter={event => { if (event.pointerType === 'mouse') changeOpen(true) }}
        onPointerLeave={event => { if (event.pointerType === 'mouse') scheduleClose() }}
        onPointerDown={() => { pointerFocus.current = true; keyboardFocused.current = false }}
        onPointerCancel={() => { pointerFocus.current = false }}
        onFocus={() => {
          if (pointerFocus.current) return
          keyboardFocused.current = true
          changeOpen(true)
        }}
        onBlur={() => { keyboardFocused.current = false; pointerFocus.current = false; scheduleClose() }}
        onClick={() => {
          changeOpen(!open)
          // Touch browsers may focus after pointerup and before the synthetic click.
          pointerFocus.current = false
        }}
      >{trigger}</button>}
    </Popover.Anchor>
    <Popover.Portal container={portalContainer}>
      <Popover.Content
        id={contentId}
        role="tooltip"
        className="m2-hover-details-content"
        side="top"
        align="center"
        sideOffset={8}
        collisionPadding={12}
        onOpenAutoFocus={event => event.preventDefault()}
        onCloseAutoFocus={event => event.preventDefault()}
        onInteractOutside={event => {
          // The anchor toggles itself; dismissing on its pointerdown would reopen on click.
          if (event.target instanceof Node && triggerRef.current?.contains(event.target)) event.preventDefault()
        }}
        onPointerEnter={event => { if (event.pointerType === 'mouse') clearTimeout(closeTimer.current) }}
        onPointerLeave={event => { if (event.pointerType === 'mouse') scheduleClose() }}
      >{children}</Popover.Content>
    </Popover.Portal>
  </Popover.Root>
}
