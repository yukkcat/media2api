import { forwardRef, useCallback, useEffect, useId, useImperativeHandle, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { ArrowLeft } from 'lucide-react'
import { Button } from './primitives'
import './detail-workspace.css'

type NavigationControls = { showContent: () => void; contentId: string }
type Props = {
  label: string
  navigationLabel: string
  contentLabel: string
  contentTitle?: string
  selectedKey: string
  navigation: (controls: NavigationControls) => ReactNode
  children: ReactNode
  className?: string
}
export type DetailWorkspaceHandle = { showContent: () => void }

/** Shared layout and navigation behavior; each feature owns its documents and states. */
export const DetailWorkspace = forwardRef<DetailWorkspaceHandle, Props>(function DetailWorkspace({ label, navigationLabel, contentLabel, contentTitle = contentLabel, selectedKey, navigation, children, className = '' }, ref) {
  const contentId = useId()
  const [view, setView] = useState<'navigation' | 'content'>('navigation')
  const panels = useRef<HTMLDivElement>(null)
  const navigationPanel = useRef<HTMLElement>(null)
  const content = useRef<HTMLElement>(null)
  const trigger = useRef<HTMLElement | null>(null)
  const positions = useRef(new Map<string, number>())
  const navigationPosition = useRef(0)
  const focusedPane = useRef<'navigation' | 'content' | null>(null)
  const focusedElement = useRef<HTMLElement | null>(null)

  const compact = useCallback(() => !!panels.current && getComputedStyle(panels.current).getPropertyValue('--m2-workspace-compact').trim() === '1', [])
  const showContent = useCallback(() => {
    const active = document.activeElement
    if (active instanceof HTMLElement && navigationPanel.current?.contains(active)) trigger.current = active
    if (navigationPanel.current?.getClientRects().length) navigationPosition.current = navigationPanel.current.scrollTop
    if (compact()) {
      focusedPane.current = 'content'
      focusedElement.current = content.current
      setView('content')
    }
    requestAnimationFrame(() => {
      if (compact() && focusedPane.current === 'content' && !content.current?.contains(document.activeElement)) content.current?.focus({ preventScroll: true })
    })
  }, [compact])
  useImperativeHandle(ref, () => ({ showContent }), [showContent])
  useLayoutEffect(() => {
    const panel = content.current
    if (panel?.getClientRects().length) panel.scrollTop = positions.current.get(selectedKey) ?? 0
    if (navigationPanel.current?.getClientRects().length) navigationPanel.current.scrollTop = navigationPosition.current
    // Keep focus in the stable pane when an action replaces its own document.
    if (focusedPane.current === 'content' && focusedElement.current && !focusedElement.current.isConnected && panel?.getClientRects().length) {
      focusedElement.current = panel
      panel.focus({ preventScroll: true })
    }
  }, [selectedKey, view])

  useEffect(() => {
    const element = panels.current
    if (!element) return
    let frame: number | undefined
    const syncLayout = () => {
      cancelAnimationFrame(frame ?? 0)
      frame = requestAnimationFrame(() => {
        const isCompact = compact()
        if (isCompact && focusedPane.current) setView(focusedPane.current)
        if (content.current?.getClientRects().length) content.current.scrollTop = positions.current.get(selectedKey) ?? 0
        if (navigationPanel.current?.getClientRects().length) navigationPanel.current.scrollTop = navigationPosition.current
        const remembered = focusedElement.current
        const target = remembered?.isConnected && remembered.getClientRects().length ? remembered : focusedPane.current === 'content' ? content.current : navigationPanel.current?.querySelector<HTMLElement>('button[aria-pressed="true"],button[aria-controls]')
        if (focusedPane.current && target && (document.activeElement === document.body || (document.activeElement === remembered && !remembered?.getClientRects().length))) target.focus({ preventScroll: true })
        // Container queries are resolved after layout. A second frame makes
        // the pane choice deterministic when the viewport changes quickly.
        frame = requestAnimationFrame(() => {
          if (compact() && focusedPane.current) setView(focusedPane.current)
        })
      })
    }
    const observer = new ResizeObserver(syncLayout)
    observer.observe(element)
    window.addEventListener('resize', syncLayout)
    return () => { observer.disconnect(); window.removeEventListener('resize', syncLayout); cancelAnimationFrame(frame ?? 0) }
  }, [compact, selectedKey])

  function showNavigation() {
    focusedPane.current = 'navigation'
    if (content.current) positions.current.set(selectedKey, content.current.scrollTop)
    setView('navigation')
    requestAnimationFrame(() => {
      if (focusedPane.current !== 'navigation' || navigationPanel.current?.contains(document.activeElement)) return
      const target = trigger.current?.isConnected ? trigger.current : navigationPanel.current?.querySelector<HTMLElement>('button[aria-controls]')
      target?.focus({ preventScroll: true })
    })
  }

  function navigate(event: KeyboardEvent<HTMLElement>) {
    if (!['ArrowUp', 'ArrowDown', 'Home', 'End'].includes(event.key) || event.altKey || event.ctrlKey || event.metaKey) return
    const buttons = [...event.currentTarget.querySelectorAll<HTMLButtonElement>('button[aria-controls]')].filter(button => button.getAttribute('aria-controls') === contentId && !button.disabled)
    const index = buttons.indexOf(event.target as HTMLButtonElement)
    if (index < 0) return
    event.preventDefault()
    const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (index + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length
    buttons[next]?.focus({ preventScroll: true })
    buttons[next]?.scrollIntoView({ block: 'nearest' })
    if (!compact()) buttons[next]?.click()
  }

  return <section className={`m2-detail-workspace${className ? ` ${className}` : ''}`} aria-label={label} onFocusCapture={event => {
    if (!(event.target instanceof HTMLElement)) return
    focusedElement.current = event.target
    const pane = navigationPanel.current?.contains(event.target) ? 'navigation' : 'content'
    focusedPane.current = pane
    // Desktop panes are both visible. Switching the compact view on focus
    // would restore scroll between pointer-down and click, moving the target.
    if (compact()) setView(pane)
  }} onBlurCapture={event => {
    if (event.relatedTarget instanceof Node && !event.currentTarget.contains(event.relatedTarget)) {
      focusedPane.current = null
      focusedElement.current = null
    }
  }}>
    <div ref={panels} className="m2-detail-workspace-panels" data-view={view}>
      <nav ref={navigationPanel} className="m2-detail-workspace-navigation" aria-label={navigationLabel} onKeyDown={navigate} onScroll={event => {
        if (event.currentTarget.getClientRects().length) navigationPosition.current = event.currentTarget.scrollTop
      }}>
        {navigation({ showContent, contentId })}
      </nav>
      <div className="m2-detail-workspace-document">
        <header className="m2-detail-workspace-content-heading">
          <Button type="button" variant="quiet" size="sm" className="m2-detail-workspace-back" onClick={showNavigation}><ArrowLeft size={14} aria-hidden="true" />返回导航</Button>
          <h3>{contentTitle}</h3>
        </header>
        <section id={contentId} ref={content} tabIndex={-1} className="m2-detail-workspace-content" aria-label={contentLabel} onScroll={event => {
          // Hiding the compact panel resets its scroll offset; retain the saved document position.
          if (event.currentTarget.getClientRects().length) positions.current.set(selectedKey, event.currentTarget.scrollTop)
        }}>
          <div key={selectedKey} className="m2-detail-workspace-content-body">{children}</div>
        </section>
      </div>
    </div>
  </section>
})

/** Standard document navigation shared by log and request detail workspaces. */
export function DetailNavigation({ children, className = '' }: { children: ReactNode; className?: string }) {
  return <div className={`m2-detail-navigation${className ? ` ${className}` : ''}`}>{children}</div>
}

type DetailNavigationItemProps = {
  icon?: ReactNode
  title: ReactNode
  description?: ReactNode
  meta?: ReactNode
  selected: boolean
  controls: string
  onSelect: () => void
  disabled?: boolean
}

export function DetailNavigationItem({ icon, title, description, meta, selected, controls, onSelect, disabled }: DetailNavigationItemProps) {
  const descriptionId = useId()
  return <Button type="button" variant="quiet" className="m2-detail-navigation-item" aria-label={typeof title === 'string' ? title : undefined} aria-describedby={description ? descriptionId : undefined} aria-pressed={selected} aria-controls={controls} disabled={disabled} onClick={onSelect}>
    {icon && <span className="m2-detail-navigation-icon" aria-hidden="true">{icon}</span>}
    <span className="m2-detail-navigation-copy"><strong>{title}</strong>{description && <small id={descriptionId}>{description}</small>}</span>
    {meta && <span className="m2-detail-navigation-meta">{meta}</span>}
  </Button>
}
