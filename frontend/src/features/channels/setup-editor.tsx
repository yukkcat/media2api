import { useEffect, useId, useRef, useState, type FormEvent } from 'react'
import { OperatorError } from '@/shared/api/transport'
import { Button, ErrorState, FormSection, FormSheetFooter, Select, TextInput } from '@/shared/ui'
import { channelPluginPackage, pluginBaseURL, type CreateChannel } from '@/shared/domain/channels'
import { pluginOptionLabel, pluginSelectionKey, type PluginSelection, type ProviderPlugin } from '@/shared/domain/plugins'
import { CredentialFields } from './credential-fields'
import { ChannelConcurrencyField } from './concurrency-field'
import { canReuseCredential, credentialProfile, emptyCredential, encodeCredential, hasCredential } from './credential-material'
import { ChannelSurface } from './workspace'
import { PluginIcon } from '@/shared/components/plugin-icon'

export function ChannelEditor({ open = true, plugins, requestedPlugin, loading, catalogError, hasMorePlugins, loadingMore, onLoadPlugins, onRetryPlugins, onClose, onSave }: { open?: boolean; plugins: ProviderPlugin[]; requestedPlugin?: PluginSelection; loading: boolean; catalogError: boolean; hasMorePlugins: boolean; loadingMore: boolean; onLoadPlugins: () => void; onRetryPlugins: () => void; onClose: () => void; onSave: (config: CreateChannel) => Promise<void> }) {
  const initialKey = requestedPlugin ? pluginSelectionKey(requestedPlugin) : ''
  const [pluginKey, setPluginKey] = useState(initialKey)
  const [name, setName] = useState(''); const [baseURL, setBaseURL] = useState('')
  const [limit, setLimit] = useState('0')
  const [credential, setCredential] = useState(emptyCredential)
  const [errors, setErrors] = useState<Record<string, string>>({}); const [failure, setFailure] = useState(''); const [busy, setBusy] = useState(false); const [locked, setLocked] = useState(false)
  const form = useRef<HTMLFormElement>(null)
  const formID = useId()
  const selected = plugins.find(item => pluginSelectionKey(item.manifest.key) === pluginKey)
  const suggestedURL = pluginBaseURL(selected)
  const includesCredential = hasCredential(credential)
  useEffect(() => { if (!open) return; setPluginKey(initialKey); setName(''); setBaseURL(''); setLimit('0'); setCredential(emptyCredential()); setErrors({}); setFailure(''); setBusy(false); setLocked(false) }, [open, initialKey])
  useEffect(() => { if (open && !initialKey && !pluginKey && plugins.length) setPluginKey(pluginSelectionKey(plugins[0].manifest.key)) }, [open, initialKey, pluginKey, plugins])
  useEffect(() => { form.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus() }, [errors])
  function changePlugin(key: string) {
    // The select can emit an empty form value while catalogue pages load.
    // Only an actual catalogue selection may replace the requested binding.
    const next = plugins.find(plugin => pluginSelectionKey(plugin.manifest.key) === key)
    if (!next || key === pluginKey) return
    if (!canReuseCredential(selected, next)) setCredential(emptyCredential())
    setPluginKey(key); setErrors({})
  }
  function close() { setCredential(emptyCredential()); onClose() }
  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (busy || locked || loading || catalogError) return
    const next: Record<string, string> = {}; let secret = ''
    if (!/^\d+$/.test(limit) || Number(limit) > 1000000) next.limit = '请输入 0–1000000 的整数，0 表示不限制。'
    if (!selected?.provider_binding) next.plugin = '请选择已注册的媒体协议插件'
    if (!name.trim()) next.name = '请填写渠道名称'; else if (new TextEncoder().encode(name.trim()).length > 128) next.name = '名称不能超过 128 字节'
    if (baseURL.trim()) { try { const url = new URL(baseURL.trim()); if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) next.baseURL = '上游地址必须是 HTTP(S)，不能包含账号或密码' } catch { next.baseURL = '请输入有效的 HTTP(S) 地址' } }
    if (includesCredential) { try { secret = encodeCredential(credential, credentialProfile(selected)) } catch (error) { next.secret = (error as Error).message } }
    setErrors(next)
    if (Object.keys(next).length || !selected?.provider_binding) return
    const payload: CreateChannel = { ...(selected.package_id ? channelPluginPackage(selected) : {}), name: name.trim(), protocol: selected.provider_binding.protocol as CreateChannel['protocol'], adapter_revision: selected.provider_binding.adapter_revision, template_revision: selected.provider_binding.template_revision ?? '', ...(baseURL.trim() ? { base_url: baseURL.trim() } : {}), status: 'ACTIVE', priority: 0, weight: 1, max_remote_operations: Number(limit), ...(secret ? { initial_credential: { name: 'default', secret, status: 'ACTIVE' } } : {}) }
    setBusy(true); setFailure(''); setCredential(emptyCredential())
    try { await onSave(payload) }
    catch (error) {
      const known = error instanceof OperatorError
      const uncertain = !known || error.outcomeUnknown
      setFailure(uncertain ? '写入结果未知。请关闭表单，刷新列表核对，不要直接重复提交。' : error.status === 409 ? '渠道配置冲突，请关闭表单并核对列表。' : error.status === 400 ? '渠道或凭据未通过校验，均未保存。请核对字段并重新填写凭据。' : '保存未完成，请核对管理连接并重新填写凭据。')
      if (uncertain || (known && [401, 409].includes(error.status))) setLocked(true)
    } finally { if (payload.initial_credential) payload.initial_credential.secret = ''; setBusy(false) }
  }
  return <ChannelSurface open={open} title="新增渠道" onClose={close} busy={busy} dirty={!!name.trim() || !!baseURL.trim() || includesCredential || limit !== '0'} footer={<FormSheetFooter form={formID} onCancel={close} submitLabel="新增渠道" loading={busy} disabled={locked || loading || catalogError || !selected} />}>
    <form id={formID} ref={form} className="m2-editor-form m2-channel-create-form" onSubmit={submit} aria-busy={busy}><fieldset disabled={busy || locked}>
      <FormSection title="协议与连接" className="m2-channel-form-section" bodyClassName="m2-channel-connection-grid">
        <div className="m2-field"><span className="m2-field-label">渠道协议插件<em>*</em></span>
          <Select aria-label="渠道协议插件" value={pluginKey} onValueChange={changePlugin} disabled={loading || catalogError} options={plugins.map(plugin => ({ value: pluginSelectionKey(plugin.manifest.key), label: pluginOptionLabel(plugin), icon: <PluginIcon entry={plugin} /> }))} placeholder="选择协议插件" />
          {loading && <small>正在读取协议插件…</small>}{catalogError && <ErrorState message="无法读取渠道协议插件。" onRetry={onRetryPlugins} compact />}
          {!loading && !catalogError && !plugins.length && <small>未找到可用于渠道的媒体协议插件。</small>}
          {requestedPlugin && !selected && !loading && <small className="m2-field-error">{hasMorePlugins ? '指定插件尚未加载，请加载更多插件。' : '指定插件或版本不可用，请选择其他插件。'}</small>}
          {hasMorePlugins && <Button type="button" size="sm" disabled={loadingMore} onClick={onLoadPlugins}>{loadingMore ? '正在加载…' : '加载更多插件'}</Button>}
          {errors.plugin && <small className="m2-field-error">{errors.plugin}</small>}
        </div>
        <label className="m2-field"><span className="m2-field-label">渠道名称<em>*</em></span><TextInput aria-label="渠道名称" value={name} onChange={event => setName(event.target.value)} aria-invalid={!!errors.name} aria-describedby={errors.name ? 'channel-name-error' : undefined} placeholder="例如：主图片渠道" />{errors.name && <small id="channel-name-error" className="m2-field-error">{errors.name}</small>}</label>
        <div className="m2-field m2-channel-field-wide"><label className="m2-field-label" htmlFor={`${formID}-url-input`}>上游地址</label><TextInput id={`${formID}-url-input`} aria-label="上游地址" value={baseURL} onChange={event => setBaseURL(event.target.value)} aria-invalid={!!errors.baseURL} aria-describedby={errors.baseURL ? 'channel-url-error' : undefined} placeholder={suggestedURL || 'https://api.example.com/v1'} />{errors.baseURL && <small id="channel-url-error" className="m2-field-error">{errors.baseURL}</small>}
        {/[{}]|YOUR_PROJECT|REGION/.test(suggestedURL) && <small className="m2-muted">请替换官方地址中的账号占位符。</small>}</div>
        <ChannelConcurrencyField value={limit} onChange={setLimit} error={errors.limit} />
      </FormSection>
      <FormSection title="渠道认证" className="m2-channel-form-section">
        <CredentialFields value={credential} onChange={setCredential} profile={credentialProfile(selected)} error={errors.secret} optional />
      </FormSection>
    </fieldset>{failure && <ErrorState message={failure} compact />}
    </form>
  </ChannelSurface>
}
