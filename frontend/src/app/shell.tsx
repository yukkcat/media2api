import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type ReactElement, type ReactNode } from 'react'
import { matchPath, NavLink, useLocation } from 'react-router-dom'
import { Activity, Box, Eye, Gauge, GitBranch, Image, Images, KeyRound, LogOut, Menu, PanelLeftClose, PanelLeftOpen, Plug, Settings, X } from 'lucide-react'
import { useOperatorSession } from './session'
import { ThemeControls } from './theme-controls'
import { SystemUpdateControl } from '@/features/system-update/control'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/shared/components/ui/tooltip'

const navigationGroups = [
  {
    label: '工作区',
    items: [
      { to: '/', label: '概览', icon: Gauge },
    ],
  },
  {
    label: '资源',
    items: [
      { to: '/channels', label: '上游渠道', icon: Image },
      { to: '/models', label: '模型管理', icon: GitBranch },
      { to: '/plugins', label: '协议插件', icon: Plug },
    ],
  },
  {
    label: '调用',
    items: [
      { to: '/client-keys', label: 'API 密钥', icon: KeyRound },
      { to: '/playground', label: '测试运行', icon: Box },
    ],
  },
  {
    label: '观测',
    items: [
      { to: '/usage', label: '使用日志', icon: Activity },
      { to: '/model-monitor', label: '模型监控', icon: Eye },
      { to: '/media', label: '媒体文件', icon: Images },
    ],
  },
  {
    label: '系统',
    items: [
      { to: '/settings', label: '系统设置', icon: Settings },
    ],
  },
]

type ShellProps = {
  children: ReactNode
  onNavigateIntent?: (path: string) => void
}

export function Shell({ children, onNavigateIntent }: ShellProps) {
  const session = useOperatorSession()
  const location = useLocation()
  const [mobileOpen, setMobileOpen] = useState(false)
  const [sidebarCollapsed, setSidebarCollapsed] = useState(() => {
    try { return localStorage.getItem('media2api.sidebar-collapsed') === 'true' } catch { return false }
  })
  const [mobileViewport, setMobileViewport] = useState(() => typeof window !== 'undefined' && window.matchMedia('(max-width: 800px)').matches)
  const mobileMenu = useRef<HTMLButtonElement>(null)
  const mobileClose = useRef<HTMLButtonElement>(null)
  const wasMobileOpen = useRef(false)

  useEffect(() => { setMobileOpen(false) }, [location.pathname])
  useEffect(() => {
    try { localStorage.setItem('media2api.sidebar-collapsed', String(sidebarCollapsed)) } catch { /* Preference is optional. */ }
  }, [sidebarCollapsed])
  useEffect(() => {
    const media = window.matchMedia('(max-width: 800px)')
    const updateViewport = () => {
      setMobileViewport(media.matches)
      if (!media.matches) setMobileOpen(false)
    }
    media.addEventListener('change', updateViewport)
    return () => media.removeEventListener('change', updateViewport)
  }, [])
  useEffect(() => {
    if (!mobileOpen) {
      if (wasMobileOpen.current) {
        wasMobileOpen.current = false
        if (mobileViewport) mobileMenu.current?.focus({ preventScroll: true })
      }
      return
    }

    wasMobileOpen.current = true
    const previousOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const focusFrame = window.requestAnimationFrame(() => mobileClose.current?.focus({ preventScroll: true }))
    const closeOnEscape = (event: globalThis.KeyboardEvent) => {
      if (event.key === 'Escape') setMobileOpen(false)
    }
    window.addEventListener('keydown', closeOnEscape)
    return () => {
      window.cancelAnimationFrame(focusFrame)
      window.removeEventListener('keydown', closeOnEscape)
      document.body.style.overflow = previousOverflow
    }
  }, [mobileOpen, mobileViewport])

  const handleDrawerKeyDown = (event: KeyboardEvent<HTMLElement>) => {
    if (event.key !== 'Tab') return
    const focusable = [...event.currentTarget.querySelectorAll<HTMLElement>('a[href], button:not([disabled])')]
      .filter(element => element.getClientRects().length > 0)
    if (!focusable.length) {
      event.preventDefault()
      return
    }
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    if (event.shiftKey && (document.activeElement === first || !event.currentTarget.contains(document.activeElement))) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && (document.activeElement === last || !event.currentTarget.contains(document.activeElement))) {
      event.preventDefault()
      first.focus()
    }
  }

  const preload = (path: string) => onNavigateIntent?.(path)
  return <TooltipProvider delayDuration={350}>
  <div className={`m2-app${mobileOpen ? ' is-mobile-open' : ''}${sidebarCollapsed ? ' is-sidebar-collapsed' : ''}`}>
    <a href="#main-content" className="m2-skip">跳到页面内容</a>
    <aside
      id="m2-sidebar"
      className={`m2-sidebar${mobileOpen ? ' is-mobile-open' : ''}${sidebarCollapsed ? ' is-collapsed' : ''}`}
      aria-label={mobileOpen && mobileViewport ? '控制台导航' : '侧边导航'}
      aria-hidden={mobileViewport && !mobileOpen ? true : undefined}
      aria-modal={mobileViewport && mobileOpen ? true : undefined}
      inert={mobileViewport && !mobileOpen}
      role={mobileViewport && mobileOpen ? 'dialog' : undefined}
      onKeyDown={mobileOpen && mobileViewport ? handleDrawerKeyDown : undefined}
    >
      <div className="m2-brand-row">
        <SidebarTooltip content="查看 GitHub 仓库" enabled={sidebarCollapsed && !mobileViewport}>
          <a href="https://github.com/yukkcat/media2api" className="m2-brand" target="_blank" rel="noopener noreferrer" aria-label="Media2API · 查看 GitHub 仓库（新窗口）">
            <img src="/favicon.svg" className="m2-brand-mark" alt="" aria-hidden="true" /><strong>Media2API</strong>
          </a>
        </SidebarTooltip>
        <button ref={mobileClose} type="button" className="m2-sidebar-close" onClick={() => setMobileOpen(false)} aria-label="关闭导航" title="关闭导航"><X size={18} /></button>
      </div>
      <nav className="m2-nav" aria-label="主导航">
        {navigationGroups.map((group, groupIndex) => <section className="m2-nav-group" key={group.label} aria-labelledby={`m2-nav-group-${groupIndex}`}>
          <h2 id={`m2-nav-group-${groupIndex}`} className="m2-nav-group-label">{group.label}</h2>
          {group.items.map(({ to, label, icon: Icon }) => {
            const isActive = matchPath({ path: to, end: to === '/' }, location.pathname) !== null
            return (
              <SidebarTooltip key={to} content={label} enabled={sidebarCollapsed && !mobileViewport}>
                <NavLink
                  to={to}
                  end={to === '/'}
                  className={`m2-nav-item${isActive ? ' is-active' : ''}`}
                  onPointerEnter={(event: PointerEvent<HTMLAnchorElement>) => { if (event.pointerType === 'mouse') preload(to) }}
                  onPointerDown={() => preload(to)}
                  onFocus={() => preload(to)}
                  onClick={() => { if (mobileViewport) setMobileOpen(false) }}
                >
                  <span className="m2-nav-icon" aria-hidden="true"><Icon size={16} strokeWidth={1.8} /></span>
                  <span className="m2-nav-label">{label}</span>
                </NavLink>
              </SidebarTooltip>
            )
          })}
        </section>)}
      </nav>
      <div className="m2-sidebar-footer">
        <SidebarTooltip content="退出登录" enabled={sidebarCollapsed && !mobileViewport}>
          <button type="button" className="m2-sidebar-action m2-sidebar-logout" onClick={session.disconnect} aria-label="退出登录"><LogOut size={16} /><span>退出登录</span></button>
        </SidebarTooltip>
        <SidebarTooltip content={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏'} enabled={!mobileViewport}>
          <button type="button" className="m2-sidebar-action m2-sidebar-toggle" onClick={() => setSidebarCollapsed(value => !value)} aria-expanded={!sidebarCollapsed} aria-controls="m2-sidebar" aria-label={sidebarCollapsed ? '展开侧边栏' : '收起侧边栏'}>
            {sidebarCollapsed ? <PanelLeftOpen size={16} /> : <PanelLeftClose size={16} />}
          </button>
        </SidebarTooltip>
      </div>
    </aside>
    {mobileOpen && <button type="button" className="m2-mobile-overlay" aria-label="关闭导航" onClick={() => setMobileOpen(false)} />}
    <div className="m2-workspace" inert={mobileViewport && mobileOpen} aria-hidden={mobileViewport && mobileOpen ? true : undefined}>
      <header className="m2-topbar">
        <div className="m2-topbar-leading">
          <button ref={mobileMenu} type="button" className="m2-mobile-menu" onClick={() => setMobileOpen(true)} aria-label="打开导航" aria-expanded={mobileOpen} aria-controls="m2-sidebar" title="打开导航"><Menu size={17} /></button>
          {session.tenant?.name && session.tenant.name !== 'Default Tenant' && <span className="m2-topbar-context">{session.tenant.name}</span>}
        </div>
        <div className="m2-topbar-actions">
          {session.api && <SystemUpdateControl api={session.api} />}
          <ThemeControls />
        </div>
      </header>
      <main id="main-content" className="m2-main">{children}</main>
    </div>
  </div>
  </TooltipProvider>
}

function SidebarTooltip({ children, content, enabled }: { children: ReactElement; content: string; enabled: boolean }) {
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!enabled) setOpen(false)
  }, [enabled])

  return <Tooltip open={enabled && open} onOpenChange={value => setOpen(enabled && value)}>
    <TooltipTrigger asChild>{children}</TooltipTrigger>
    <TooltipContent side="right">{content}</TooltipContent>
  </Tooltip>
}
