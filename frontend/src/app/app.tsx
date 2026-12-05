import { lazy, Suspense, useCallback } from 'react'
import { Navigate, Routes, Route, useLocation, useNavigate } from 'react-router-dom'
import { useOperatorSession } from './session'
import { Shell } from './shell'
import { Button } from '@/shared/components/primitives'
import { PageErrorBoundary } from '@/shared/components/error-boundary'
import { ToastProvider } from '@/shared/components/toasts'

const loadLoginPage = () => import('@/features/login/page')
const loadOverview = () => import('@/features/overview/page')
const loadChannels = () => import('@/features/channels/page')
const loadClientKeys = () => import('@/features/client-keys/page')
const loadPlugins = () => import('@/features/plugins/page')
const loadPlayground = () => import('@/features/playground/page')
const loadUsage = () => import('@/features/usage/page')
const loadModels = () => import('@/features/models/page')
const loadModelMonitor = () => import('@/features/model-monitor/page')
const loadMedia = () => import('@/features/media/page')
const loadSettings = () => import('@/features/settings/page')

const routePreloaders: Record<string, () => Promise<unknown>> = {
  '/': loadOverview,
  '/channels': loadChannels,
  '/models': loadModels,
  '/model-monitor': loadModelMonitor,
  '/plugins': loadPlugins,
  '/client-keys': loadClientKeys,
  '/playground': loadPlayground,
  '/usage': loadUsage,
  '/media': loadMedia,
  '/settings': loadSettings,
}

export function preloadManagementRoute(path: string) {
  void routePreloaders[path]?.().catch(() => undefined)
}

const LoginPage = lazy(() => loadLoginPage().then(({ LoginPage }) => ({ default: LoginPage })))
const Overview = lazy(() => loadOverview().then(({ Overview }) => ({ default: Overview })))
const ChannelsPage = lazy(() => loadChannels().then(({ ChannelsPage }) => ({ default: ChannelsPage })))
const ClientKeysPage = lazy(() => loadClientKeys().then(({ ClientKeysPage }) => ({ default: ClientKeysPage })))
const PluginsPage = lazy(() => loadPlugins().then(({ PluginsPage }) => ({ default: PluginsPage })))
const PlaygroundPage = lazy(() => loadPlayground().then(({ PlaygroundPage }) => ({ default: PlaygroundPage })))
const UsagePage = lazy(() => loadUsage().then(({ UsagePage }) => ({ default: UsagePage })))
const ModelsPage = lazy(() => loadModels().then(({ ModelsPage }) => ({ default: ModelsPage })))
const ModelMonitorPage = lazy(() => loadModelMonitor().then(({ ModelMonitorPage }) => ({ default: ModelMonitorPage })))
const MediaPage = lazy(() => loadMedia().then(({ MediaPage }) => ({ default: MediaPage })))
const SettingsPage = lazy(() => loadSettings().then(({ SettingsPage }) => ({ default: SettingsPage })))

export function App() {
  return <Routes><Route path="/login" element={<Suspense fallback={<LoginLoading />}><LoginPage /></Suspense>} /><Route path="*" element={<ManagementPages />} /></Routes>
}

function ManagementPages() {
  const session = useOperatorSession()
  const location = useLocation()
  const navigate = useNavigate()
  const connect = useCallback(() => navigate('/login'), [navigate])
  if (!session.connected) {
    if (session.connecting) return <LoginLoading />
    if (session.restoreFailed) {
      return <div className="m2-not-found" role="alert">
        <span>连接中断</span>
        <h1>管理服务暂时不可用</h1>
        <p>{session.connectionError ?? '正在等待后端服务恢复，已保留当前登录凭证。'}</p>
        <div style={{ display: 'flex', gap: '8px', justifyContent: 'center', flexWrap: 'wrap' }}>
          <Button variant="primary" onClick={() => void session.retryRestore()}>重新连接</Button>
          <Button variant="secondary" onClick={() => { session.disconnect(); navigate('/login', { replace: true, state: { returnTo: location.pathname + location.search + location.hash } }) }}>重新登录</Button>
        </div>
      </div>
    }
    return <Navigate to="/login" replace state={{ returnTo: location.pathname + location.search + location.hash }} />
  }
  return <ToastProvider key={`${session.sessionId}:${session.tenant?.id}`}><Shell onNavigateIntent={preloadManagementRoute}><PageErrorBoundary resetKey={location.pathname}><Suspense fallback={<RouteLoading pathname={location.pathname} />}><Routes>
    <Route path="/" element={<Overview onConnect={connect} />} />
    <Route path="/channels" element={<ChannelsPage onConnect={connect} />} />
    <Route path="/models" element={<ModelsPage onConnect={connect} />} />
    <Route path="/model-monitor" element={<ModelMonitorPage onConnect={connect} />} />
    <Route path="/client-keys" element={<ClientKeysPage onConnect={connect} />} />
    <Route path="/plugins" element={<PluginsPage onConnect={connect} />} />
    <Route path="/playground" element={<PlaygroundPage onConnect={connect} />} />
    <Route path="/usage" element={<UsagePage onConnect={connect} />} />
    <Route path="/media" element={<MediaPage onConnect={connect} />} />
    <Route path="/settings" element={<SettingsPage onConnect={connect} />} />
    <Route path="*" element={<NotFound />} />
  </Routes></Suspense></PageErrorBoundary></Shell></ToastProvider>
}

function LoginLoading() {
  return <div className="m2-loading" role="status"><span className="m2-button-spinner" aria-hidden="true" />页面加载中</div>
}

function RouteLoading({ pathname }: { pathname: string }) {
  const variant = pathname === '/' ? 'overview' : pathname === '/channels' ? 'channels' : pathname === '/model-monitor' ? 'models' : 'resource'
  return <div className={`m2-route-loading m2-route-loading--${variant}`} role="status" aria-busy="true" aria-label="正在加载页面">
    <span className="sr-only">正在加载页面</span>
    <div className="m2-route-loading-heading" aria-hidden="true"><i /><i /></div>
    <div className="m2-route-loading-metrics" aria-hidden="true">{Array.from({ length: variant === 'overview' ? 4 : 3 }, (_, index) => <i key={index} />)}</div>
    {variant === 'overview' ? <div className="m2-route-loading-panels" aria-hidden="true"><i /><i /></div> : variant === 'models' ? <div className="m2-route-loading-panels" aria-hidden="true"><i /><i /><i /><i /></div> : <div className="m2-route-loading-table" aria-hidden="true">{Array.from({ length: 5 }, (_, index) => <i key={index} />)}</div>}
  </div>
}

function NotFound() {
  const navigate = useNavigate()
  return <div className="m2-not-found"><span>404</span><h1>页面不存在</h1><p>这条路径还没有加入控制台。</p><Button variant="primary" onClick={() => navigate('/')}>回到概览</Button></div>
}
