import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { isLosslessNumber, stringify } from 'lossless-json'
import { useOperatorSession } from '@/app/session'
import type { components } from '@/shared/api/generated'
import { OperatorError, operatorInt64 } from '@/shared/api/transport'
import { Button, ErrorState, LoadingState } from '@/shared/ui'
import { Switch } from '@/shared/components/switch'
import type { Channel } from '@/shared/domain/channels'
import { validateResponseRules } from './response-rules-data'
import type { PreparedChannelSave } from './draft-save'

export type ChannelPolicy = components['schemas']['ChannelPolicy']
export type PolicyUpdate = components['schemas']['SaveChannelPolicy']
export const pretty = (value: unknown) => stringify(value, null, 2) ?? ''
export function same(a: unknown, b: unknown): boolean {
  const sorted = (value: unknown): unknown => isLosslessNumber(value) ? value : Array.isArray(value) ? value.map(sorted) : value && typeof value === 'object' ? Object.fromEntries(Object.entries(value).sort(([a], [b]) => a.localeCompare(b)).map(([key, item]) => [key, sorted(item)])) : value
  return stringify(sorted(a)) === stringify(sorted(b))
}
function readPolicy(value: unknown, writing = false): ChannelPolicy {
  try {
    const data = value as ChannelPolicy
    if (!data || BigInt(operatorInt64(data.version).value) < 1n || !data.policy || !data.policy.media || !data.policy.request || !data.policy.errors || !Array.isArray(data.image_rules?.rules) || BigInt(operatorInt64(data.image_rules.version).value) < 0n || BigInt(operatorInt64(data.response_rules?.version).value) < 1n || !data.response_rules.rules || validateResponseRules(data.response_rules.rules)) throw new Error()
    return data
  } catch { throw new OperatorError(200, 'invalid_response', writing ? '保存结果未知，请重新读取核实。' : '渠道配置不完整，请检查管理服务版本。', null, null, writing) }
}
export function useChannelPolicy(channel: Channel) {
  const { api, tenant, sessionId } = useOperatorSession()
  const path = `/operator/v1/tenants/${tenant!.id}/channels/${channel.id}/policy`
  const key = ['channel-policy', sessionId, path] as const
  const query = useQuery({ queryKey: key, queryFn: async ({ signal }) => readPolicy(await api!.get(path, signal)), retry: false, refetchOnWindowFocus: false })
  return { ...query, path, key }
}
export function PolicyLoading({ query }: { query: ReturnType<typeof useChannelPolicy> }) {
  return query.isPending ? <LoadingState label="正在读取渠道配置…" /> : <ErrorState message={query.error?.message || '渠道配置读取失败。'} onRetry={() => void query.refetch()} />
}

/** Each tab owns its draft; a save in another tab only advances the shared version. */
export function usePolicyDraft<T>(query: ReturnType<typeof useChannelPolicy>, select: (policy: ChannelPolicy) => T) {
  const { api, tenant, sessionId } = useOperatorSession(), client = useQueryClient()
  const [state, setState] = useState(() => ({ seen: query.data!, baseline: select(query.data!), draft: select(query.data!), locked: false }))
  const [busy, setBusy] = useState(false), [error, setError] = useState('')
  const request = useRef<AbortController | null>(null)
  useEffect(() => () => request.current?.abort(), [api])
  const dirty = !same(state.draft, state.baseline)
  if (query.data && query.data !== state.seen) {
    const next = select(query.data)
    if (same(next, state.baseline)) setState({ ...state, seen: query.data })
    else if (!dirty && !state.locked) setState({ seen: query.data, baseline: next, draft: next, locked: false })
    else setState({ ...state, seen: query.data, locked: true })
  }
  function change(draft: T) { setState(current => ({ ...current, draft })); setError('') }
  function prepare(build: (draft: T, latest: ChannelPolicy) => Omit<PolicyUpdate, 'expected_version'>): PreparedChannelSave | null {
    if (busy || state.locked || !dirty) return null
    let update: Omit<PolicyUpdate, 'expected_version'>
    try { update = build(state.draft, state.seen) } catch (cause) { setError(cause instanceof Error ? cause.message : '请检查配置。'); return null }
    return async versions => {
      const latest = versions.policy(state.seen)
      const expectedResponse = update.response_rules !== undefined ? versions.channel(update.expected_response_rules_version ?? state.seen.response_rules.version) : undefined
      const controller = new AbortController(); request.current = controller; setBusy(true); setError('')
      try {
        const value = readPolicy(await api!.put(query.path, { ...update, expected_version: operatorInt64(latest.version), ...(update.expected_image_rules_version !== undefined ? { expected_image_rules_version: operatorInt64(update.expected_image_rules_version) } : {}), ...(expectedResponse !== undefined ? { expected_response_rules_version: operatorInt64(expectedResponse) } : {}) }, controller.signal), true)
        if (controller.signal.aborted) return false
        if (BigInt(operatorInt64(value.version).value) < BigInt(operatorInt64(latest.version).value)) throw new OperatorError(200, 'invalid_response', '保存结果未知，请重新读取核实。', null, null, true)
        versions.recordPolicy(latest, value)
        if (expectedResponse !== undefined) versions.recordChannel(expectedResponse, value.response_rules.version)
        const next = select(value)
        setState({ seen: value, baseline: next, draft: next, locked: false })
        client.setQueryData(query.key, value)
        // Response classification shares the channel config version and changes
        // statistics evaluation. Refresh queries without failing a confirmed save.
        if (expectedResponse !== undefined) {
          void client.invalidateQueries({ queryKey: ['channels', sessionId, tenant!.id] }).catch(() => undefined)
          void client.invalidateQueries({ queryKey: ['channel-statistics', sessionId, tenant!.id] }).catch(() => undefined)
          void client.invalidateQueries({ queryKey: ['overview-resources', sessionId, tenant!.id] }).catch(() => undefined)
          void client.invalidateQueries({ queryKey: ['model-monitor-statistics', sessionId, tenant!.id] }).catch(() => undefined)
        }
        return true
      } catch (cause) {
        if (controller.signal.aborted) return false
        setError(cause instanceof Error ? cause.message : '保存失败，请重试。')
        if (cause instanceof OperatorError && (cause.outcomeUnknown || [200, 401, 409].includes(cause.status))) setState(current => ({ ...current, locked: true }))
        return false
      } finally { if (!controller.signal.aborted) setBusy(false) }
    }
  }
  async function reload() {
    if (busy) return
    const controller = new AbortController(); request.current = controller
    setBusy(true); setError('')
    try {
      const value = readPolicy(await api!.get(query.path, controller.signal))
      if (controller.signal.aborted) return
      const next = select(value)
      setState({ seen: value, baseline: next, draft: next, locked: false })
      client.setQueryData(query.key, value)
    } catch (cause) { if (!controller.signal.aborted) setError(cause instanceof Error ? cause.message : '读取失败，请重试。') } finally { if (!controller.signal.aborted) setBusy(false) }
  }
  return { ...state, busy, error, dirty, change, prepare, reload }
}
export function PolicyFeedback({ error, locked, busy, reload }: { error: string; locked: boolean; busy: boolean; reload: () => Promise<void> }) {
  return <>{(error || locked) && <p role="alert" className="m2-field-error">{error || '此页配置已在其他位置更改，请重新读取后编辑。'}</p>}{locked && <Button size="sm" type="button" disabled={busy} onClick={() => void reload()}>重新读取（替换此页草稿）</Button>}</>
}
export function PolicySwitch({ label, hint, checked, onChange, pending = false, children }: { label: string; hint?: string; checked: boolean | undefined; onChange: (value: boolean) => void; pending?: boolean; children?: ReactNode }) {
  const hintID = useId()
  return <div className="m2-policy-switch-field">
    <div className="m2-policy-switch-heading">
      <div className="m2-policy-section-intro">
        <span className="m2-policy-switch-label">{label}</span>
        {hint && <small id={hintID}>{hint}</small>}
      </div>
      <div className="m2-policy-switch-controls">{checked === undefined ? <span className="m2-policy-switch-unavailable">{pending ? '读取中…' : '未读取'}</span> : <Switch label={label} checked={checked} onChange={onChange} aria-describedby={hint ? hintID : undefined} />}</div>
    </div>
    {children}
  </div>
}
