import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Button, ErrorState, Select, TableCheckbox, TextInput } from '@/shared/ui'
import { OperatorError } from '@/shared/api/transport'
import { channelPlugin, channelPluginName, channelPluginFilter, channelPluginPackage, channelPluginSelectionKey, pluginBaseURL } from '@/shared/domain/channels'
import { pluginOptionLabel } from '@/shared/domain/plugins'
import type { ChannelsController } from './use-channels'
import type { Channel, Credential } from '@/shared/domain/channels'
import { CredentialFields } from './credential-fields'
import { ChannelConcurrencyField } from './concurrency-field'
import { canReuseCredential, credentialProfile, emptyCredential, encodeCredential, hasCredential } from './credential-material'
import { ChannelDraft, useChannelBusy, useChannelSave } from './workspace'
import type { PreparedChannelSave } from './draft-save'
import { PluginIcon } from '@/shared/components/plugin-icon'
import { ProtocolIcon } from '@/shared/components/protocol-icon'
import { PolicySection } from './policy-section'

export function ChannelBasicSettings({ controller }: { controller: ChannelsController }) {
  const channel = controller.selected!
  const saveSettings = useChannelSave()
  const workspaceBusy = useChannelBusy()
  const [baseline, setBaseline] = useState(channel)
  const [name, setName] = useState(channel.name)
  const [limit, setLimit] = useState(String(channel.max_remote_operations))
  const [priority, setPriority] = useState(String(channel.priority ?? 0))
  const [weight, setWeight] = useState(String(channel.weight ?? 1))
  const [applyRouting, setApplyRouting] = useState(false)
  const [url, setURL] = useState(channel.base_url ?? '')
  const [requestedSelection, setSelection] = useState<string | null>(null)
  const [material, setMaterial] = useState(emptyCredential)
  const [replacement, setReplacement] = useState<Credential | null>(null)
  const [failure, setFailure] = useState('')
  const [errors, setErrors] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const [locked, setLocked] = useState(false)
  const formID = useId()
  const form = useRef<HTMLFormElement>(null)
  // Keep protocol selection in this drawer. A provider plugin carries both the
  // adapter revision and the protocol that the channel will use after saving.
  // The catalogue is already limited to published image providers by the
  // controller, so do not hide cross-protocol choices here.
  const plugins = controller.plugins
  const currentPlugin = channelPlugin(baseline, plugins)
  const baselineSelection = channelPluginFilter(baseline, plugins)
  const selection = requestedSelection ?? baselineSelection
  const plugin = plugins.find(item => channelPluginSelectionKey(item) === selection)
  const selectionChanged = selection !== baselineSelection
  const bindingChanged = !!plugin?.provider_binding && (plugin.provider_binding.protocol !== baseline.protocol || plugin.provider_binding.adapter_revision !== (baseline.adapter_revision ?? '') || (plugin.provider_binding.template_revision ?? '') !== (baseline.template_revision ?? ''))
  const selectedProtocol = (plugin?.provider_binding?.protocol ?? channel.protocol) as Channel['protocol']
  const protocolChanged = selectedProtocol !== baseline.protocol
  const profile = credentialProfile(plugin)
  const needsCredential = bindingChanged && !canReuseCredential(currentPlugin, plugin)
  const credentialHint = needsCredential
    ? currentPlugin ? '新插件的认证格式不同，请填写完整认证信息；保存前原 Key 保持不变。' : '无法确认原插件的认证格式，请填写新插件的认证信息；保存前原 Key 保持不变。'
    : undefined
  // A channel has one logical upstream credential. Older rotations remain
  // server-side for in-flight jobs, but are not user-managed credentials.
  const key = controller.credentials.data?.pages.flatMap(page => page.data).find(item => item.status === 'ACTIVE' && item.secret_configured)
  const credentialChanged = hasCredential(material)
  const schedulingChanged = priority !== String(baseline.priority ?? 0) || weight !== String(baseline.weight ?? 1)
  const dirty = limit !== String(baseline.max_remote_operations) || name !== baseline.name || url !== (baseline.base_url ?? '') || selectionChanged || credentialChanged || schedulingChanged || applyRouting

  const reset = useCallback((value: typeof channel = channel) => {
    setBaseline(value); setLimit(String(value.max_remote_operations)); setPriority(String(value.priority ?? 0)); setWeight(String(value.weight ?? 1)); setApplyRouting(false); setName(value.name); setURL(value.base_url ?? ''); setSelection(null); setMaterial(emptyCredential()); setReplacement(null); setFailure(''); setErrors({}); setLocked(false)
  }, [channel])
  async function reconcile() {
    if (busy) return
    setBusy(true)
    try { reset(await controller.reloadChannelSettings()) } catch { setFailure('重新读取失败，请重试。核对成功前不能再次保存。') } finally { setBusy(false) }
  }
  useEffect(() => { if (!dirty && !busy && !locked && channel !== baseline) reset(channel) }, [channel, baseline, dirty, busy, locked, reset])
  useEffect(() => { form.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus() }, [errors])

  function selectPlugin(value: string) {
    const next = plugins.find(item => channelPluginSelectionKey(item) === value)
    if (!next || value === selection) return
    if (!canReuseCredential(plugin, next)) { setMaterial(emptyCredential()); setReplacement(null) }
    setSelection(value); setErrors({})
  }

  function prepare(): PreparedChannelSave | null {
    if (busy || locked || !dirty) return null
    const next: Record<string, string> = {}
    if (selectionChanged && !plugin?.provider_binding) next.plugin = '请选择已发布的协议插件版本。'
    if (!/^\d+$/.test(limit) || Number(limit) > 1000000) next.limit = '请输入 0–1000000 的整数，0 表示不限制。'
    if (!/^\d+$/.test(priority) || Number(priority) > 1000000) next.priority = '请输入 0–1000000 的整数，数字越小越优先。'
    if (!/^\d+$/.test(weight) || Number(weight) < 1 || Number(weight) > 1000000) next.weight = '请输入 1–1000000 的整数，同级按权重分配。'
    if (!name.trim() || new TextEncoder().encode(name.trim()).length > 128) next.name = '请填写 128 字节以内的渠道名称。'
    if (!url.trim() && baseline.base_url) next.url = '请填写上游地址。'
    if (url.trim()) { try { const value = new URL(url.trim()); if (!['http:', 'https:'].includes(value.protocol) || value.username || value.password) next.url = '请输入不含账号或密码的 HTTP(S) 地址。' } catch { next.url = '请输入有效的上游地址。' } }
    let secret = ''
    if (needsCredential && !credentialChanged) {
      next.secret = credentialHint!
    } else if (credentialChanged) {
      try { secret = encodeCredential(material, profile) } catch (cause) { next.secret = (cause as Error).message }
    }
    setErrors(next)
    if (Object.keys(next).length) return null
    const config = { name: name.trim(), ...(url.trim() ? { base_url: url.trim() } : {}), max_remote_operations: Number(limit), ...(schedulingChanged ? { priority: Number(priority), weight: Number(weight) } : {}), apply_routing_to_models: applyRouting, ...(protocolChanged ? { protocol: selectedProtocol } : {}), ...(bindingChanged && plugin?.provider_binding ? { adapter_revision: plugin.provider_binding.adapter_revision, template_revision: plugin.provider_binding.template_revision ?? '' } : {}), ...(selectionChanged ? channelPluginPackage(plugin) : {}), expected_version: baseline.config_version, ...(secret ? { credential: { secret, ...(replacement ? { replaces_credential_id: replacement.id, expected_version: replacement.config_version } : {}) } } : {}) }
    return async versions => {
      config.expected_version = versions.channel(config.expected_version)
      setBusy(true); setFailure(''); setMaterial(emptyCredential())
      try {
        const value = await controller.saveChannelConfig(config)
        versions.recordChannel(config.expected_version, value.config_version)
        reset(value)
        return true
      } catch (cause) {
        setFailure(cause instanceof Error ? cause.message : '保存结果未知，请重新读取核对。')
        if (!(cause instanceof OperatorError) || cause.outcomeUnknown || [401, 409].includes(cause.status)) setLocked(true)
        return false
      } finally { if (config.credential) config.credential.secret = ''; setBusy(false) }
    }
  }
  return <section aria-label="渠道基本设置" className="m2-channel-basic m2-channel-policy">
    <ChannelDraft tab="connection" busy={busy} dirty={dirty} blocked={locked} prepare={prepare} />
    <form id={formID} ref={form} onSubmit={event => { event.preventDefault(); void saveSettings() }} className="m2-editor-form">
      <fieldset disabled={workspaceBusy || locked}>
        <PolicySection title="连接信息">
        <div className="m2-channel-connection-grid">
        <div className="m2-field"><span className="m2-field-label">渠道协议插件</span><Select aria-label="渠道协议插件" disabled={controller.catalog.isPending || !!controller.catalog.error} value={selection} onValueChange={selectPlugin} options={[...(!plugins.some(item => channelPluginSelectionKey(item) === selection) ? [{ value: selection, label: `${channelPluginName(baseline, plugins)}（当前版本不可选）`, icon: <ProtocolIcon protocol={channel.protocol} plugin={currentPlugin} size={21} /> }] : []), ...plugins.map(item => ({ value: channelPluginSelectionKey(item), label: pluginOptionLabel(item), icon: <PluginIcon entry={item} /> }))]} />{errors.plugin && <small className="m2-field-error">{errors.plugin}</small>}{selectionChanged && plugin && <p className="m2-channel-migration-note" role="status">已选择 {pluginOptionLabel(plugin)}。{bindingChanged ? '请确认上游地址和 Key 与插件匹配。' : '此版本沿用当前已安装的协议实现。'}</p>}{controller.catalog.error && <ErrorState compact message="插件目录读取失败。" onRetry={() => void controller.catalog.refetch()} />}</div>
        <label className="m2-field"><span className="m2-field-label">渠道名称</span><TextInput aria-label="渠道名称" value={name} onChange={event => setName(event.target.value)} aria-invalid={!!errors.name} />{errors.name && <small className="m2-field-error">{errors.name}</small>}</label>
        <div className="m2-field m2-channel-field-wide"><label className="m2-field-label" htmlFor={`${formID}-url-input`}>上游地址</label><TextInput id={`${formID}-url-input`} aria-label="上游地址" value={url} onChange={event => setURL(event.target.value)} placeholder={pluginBaseURL(plugin) || 'https://api.example.com/v1'} aria-invalid={!!errors.url} />{errors.url && <small className="m2-field-error">{errors.url}</small>}</div>
        <ChannelConcurrencyField value={limit} onChange={setLimit} error={errors.limit} />
        </div>
        </PolicySection>
        <PolicySection title="默认调度" description="新关联的模型默认使用这组优先级和权重。需要让已有模型一起采用时，勾选同步后保存。">
        <div className="m2-channel-scheduling-grid">
          <label className="m2-field"><span className="m2-field-label">默认优先级</span><TextInput aria-label="默认优先级" type="number" min={0} max={1000000} step={1} value={priority} onChange={event => setPriority(event.target.value)} aria-invalid={!!errors.priority} />{errors.priority && <small className="m2-field-error">{errors.priority}</small>}</label>
          <label className="m2-field"><span className="m2-field-label">默认权重</span><TextInput aria-label="默认权重" type="number" min={1} max={1000000} step={1} value={weight} onChange={event => setWeight(event.target.value)} aria-invalid={!!errors.weight} />{errors.weight && <small className="m2-field-error">{errors.weight}</small>}</label>
          <label className="m2-channel-scheduling-sync"><TableCheckbox label="同步到全部关联模型" checked={applyRouting} onChange={setApplyRouting} /><span><strong>同步到全部关联模型</strong><small>会更新此渠道当前关联的所有模型路由；单个模型仍可在模型管理中覆盖。</small></span></label>
        </div>
        </PolicySection>
        <PolicySection title="渠道认证">
        {controller.credentials.isPending ? <p className="m2-rules-help">读取上游 Key 状态…</p> : controller.credentials.error ? <ErrorState compact message="读取上游 Key 失败，请重试。" onRetry={controller.refreshCredentials} /> : <CredentialFields value={material} onChange={value => { if (!hasCredential(material)) setReplacement(key ?? null); setMaterial(value) }} profile={profile} optional={!needsCredential} configured={!!key?.secret_configured && !needsCredential} hint={credentialHint} error={errors.secret} />}
        </PolicySection>
      </fieldset>
      {failure && <ErrorState message={failure} compact />}
      {locked && <Button size="sm" type="button" disabled={workspaceBusy} onClick={() => void reconcile()}>重新读取并核对</Button>}
    </form>
  </section>
}
