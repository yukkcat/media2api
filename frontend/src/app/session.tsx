import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { OperatorClient, OperatorError } from '../shared/api/transport'
import type { Tenant, TenantPage } from '../shared/api/types'

type SessionState = {
  connected: boolean
  connecting: boolean
  restoreFailed: boolean
  connectionError: string | null
  tenant: Tenant | null
  tenants: Tenant[]
  tenantNextAfter?: string
  api: OperatorClient | null
  sessionId: number
}

type OperatorSession = SessionState & {
  connect: (token: string) => Promise<boolean>
  retryRestore: () => Promise<boolean>
  disconnect: () => void
  selectTenant: (id: string) => void
  loadMoreTenants: () => Promise<void>
}

const initialState: SessionState = {
  connected: false,
  connecting: false,
  restoreFailed: false,
  connectionError: null,
  tenant: null,
  tenants: [],
  api: null,
  sessionId: 0,
}

const SESSION_TOKEN_KEY = 'media2api.operator-token'
const RESTORE_RETRY_DELAYS_MS = [350, 900]

function readStoredToken(): string {
  try {
    const persisted = window.localStorage.getItem(SESSION_TOKEN_KEY)?.trim() ?? ''
    if (persisted) return persisted
    const legacy = window.sessionStorage.getItem(SESSION_TOKEN_KEY)?.trim() ?? ''
    if (legacy) {
      window.localStorage.setItem(SESSION_TOKEN_KEY, legacy)
      window.sessionStorage.removeItem(SESSION_TOKEN_KEY)
    }
    return legacy
  } catch {
    return ''
  }
}

function storeToken(token: string) {
  try {
    window.localStorage.setItem(SESSION_TOKEN_KEY, token)
    window.sessionStorage.removeItem(SESSION_TOKEN_KEY)
  } catch { /* Optional browser persistence. */ }
}

function removeStoredToken() {
  try {
    window.localStorage.removeItem(SESSION_TOKEN_KEY)
    window.sessionStorage.removeItem(SESSION_TOKEN_KEY)
  } catch { /* Optional browser persistence. */ }
}

function isTransientRestoreError(error: unknown): boolean {
  if (!(error instanceof OperatorError)) return true
  return error.status === 0 || error.status === 429 || error.status >= 500
}

function waitDelay(ms: number): Promise<void> {
  return new Promise(resolve => window.setTimeout(resolve, ms))
}

const SessionContext = createContext<OperatorSession | null>(null)

function readableError(error: unknown): string {
  return error instanceof OperatorError ? error.message : '管理连接失败，请检查服务配置'
}

export function OperatorSessionProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient()
  const [state, setState] = useState<SessionState>(() => ({ ...initialState, connecting: !!readStoredToken() }))
  const stateRef = useRef(state)
  stateRef.current = state
  const clientRef = useRef<OperatorClient | null>(null)
  const generation = useRef(0)
  const loadingTenants = useRef(false)

  const reset = useCallback((connectionError: string | null = null, clearStoredToken = false, restoreFailed = false) => {
    generation.current += 1
    clientRef.current?.close()
    clientRef.current = null
    loadingTenants.current = false
    if (clearStoredToken) removeStoredToken()
    queryClient.clear()
    setState((previous) => ({ ...initialState, connectionError, restoreFailed, sessionId: previous.sessionId + 1 }))
  }, [queryClient])

  const disconnect = useCallback(() => reset(null, true, false), [reset])

  const establish = useCallback(async (token: string, restore: boolean) => {
    reset()
    const currentGeneration = generation.current
    setState((previous) => ({ ...previous, connecting: true, restoreFailed: false }))
    let lastError: unknown = null
    const maxAttempts = restore ? RESTORE_RETRY_DELAYS_MS.length + 1 : 1

    for (let attempt = 0; attempt < maxAttempts; attempt++) {
      if (attempt > 0) {
        await waitDelay(RESTORE_RETRY_DELAYS_MS[attempt - 1])
        if (generation.current !== currentGeneration) return false
      }
      let client: OperatorClient | null = null
      try {
        client = new OperatorClient(token, {
          onUnauthorized: () => {
            if (clientRef.current === client) reset('管理令牌无效或已失效，请重新登录。', true, false)
          },
        })
        clientRef.current = client
        // The console is intentionally single-scope for now. Keep the tenant
        // collection in memory for the API boundary, but select the first
        // available scope automatically so the product does not expose a
        // confusing "workspace" step before any resource can be viewed.
        const page = await client.get<TenantPage>('/operator/v1/tenants?limit=100')
        if (generation.current !== currentGeneration || clientRef.current !== client) return false
        if (!Array.isArray(page.data)) throw new OperatorError(200, 'invalid_response', '管理服务未返回有效的配置范围列表')
        storeToken(token)
        setState((previous) => ({
          ...previous,
          connected: true,
          connecting: false,
          restoreFailed: false,
          connectionError: null,
          api: client,
          tenants: page.data,
          tenant: page.data[0] ?? null,
          tenantNextAfter: page.next_after,
        }))
        return true
      } catch (error) {
        if (generation.current !== currentGeneration) return false
        lastError = error
        if (!restore || !isTransientRestoreError(error)) break
      }
    }

    const unauthorized = lastError instanceof OperatorError && lastError.status === 401
    if (restore && !unauthorized) {
      reset(readableError(lastError), false, true)
      return false
    }
    reset(readableError(lastError), unauthorized, false)
    return false
  }, [reset])

  const connect = useCallback((token: string) => establish(token, false), [establish])

  const retryRestore = useCallback(async () => {
    const token = readStoredToken()
    if (!token) {
      reset(null, true, false)
      return false
    }
    return establish(token, true)
  }, [establish, reset])

  const selectTenant = useCallback((id: string) => {
    const current = stateRef.current
    const tenant = current.tenants.find((item) => item.id === id)
    if (!current.connected || !tenant || current.tenant?.id === id) return
    generation.current += 1
    loadingTenants.current = false
    clientRef.current?.cancelPending()
    queryClient.clear()
    setState((previous) => ({ ...previous, tenant, connectionError: null, sessionId: previous.sessionId + 1 }))
  }, [queryClient])

  const loadMoreTenants = useCallback(async () => {
    const current = stateRef.current
    const client = clientRef.current
    if (!current.connected || !client || !current.tenantNextAfter || loadingTenants.current) return
    const currentGeneration = generation.current
    loadingTenants.current = true
    try {
      const params = new URLSearchParams({ limit: '20', after: current.tenantNextAfter })
      const page = await client.get<TenantPage>(`/operator/v1/tenants?${params}`)
      if (generation.current !== currentGeneration || clientRef.current !== client) return
      if (!Array.isArray(page.data)) throw new OperatorError(200, 'invalid_response', '管理服务未返回有效的配置范围列表')
      setState((previous) => ({
        ...previous,
        tenants: [...previous.tenants, ...page.data.filter((item) => !previous.tenants.some((known) => known.id === item.id))],
        tenantNextAfter: page.next_after,
        connectionError: null,
      }))
    } catch (error) {
      if (generation.current !== currentGeneration) return
      setState((previous) => ({ ...previous, connectionError: readableError(error) }))
    } finally {
      if (generation.current === currentGeneration) loadingTenants.current = false
    }
  }, [])

  useEffect(() => () => {
    generation.current += 1
    clientRef.current?.close()
    clientRef.current = null
    queryClient.clear()
  }, [queryClient])

  useEffect(() => {
    const token = readStoredToken()
    if (!token) return
    const timer = window.setTimeout(() => void establish(token, true), 0)
    return () => window.clearTimeout(timer)
  }, [establish])

  useEffect(() => {
    const onStorage = (event: StorageEvent) => {
      if (event.storageArea !== window.localStorage) return
      if (event.key !== null && event.key !== SESSION_TOKEN_KEY) return
      const nextToken = event.key === null ? readStoredToken() : (event.newValue?.trim() ?? '')
      if (!nextToken) {
        if (stateRef.current.connected || stateRef.current.connecting || stateRef.current.restoreFailed) {
          reset(null, false, false)
        }
        return
      }
      if (!stateRef.current.connected && !stateRef.current.connecting) {
        void establish(nextToken, true)
      }
    }
    const onRecover = () => {
      if (stateRef.current.restoreFailed && !stateRef.current.connecting) {
        void retryRestore()
      }
    }
    window.addEventListener('storage', onStorage)
    window.addEventListener('online', onRecover)
    window.addEventListener('focus', onRecover)
    return () => {
      window.removeEventListener('storage', onStorage)
      window.removeEventListener('online', onRecover)
      window.removeEventListener('focus', onRecover)
    }
  }, [establish, reset, retryRestore])

  return <SessionContext.Provider value={{ ...state, connect, retryRestore, disconnect, selectTenant, loadMoreTenants }}>{children}</SessionContext.Provider>
}

export function useOperatorSession(): OperatorSession {
  const session = useContext(SessionContext)
  if (!session) throw new Error('管理页面必须位于 OperatorSessionProvider 内')
  return session
}
