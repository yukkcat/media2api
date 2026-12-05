import { useToast } from '@/shared/components/toasts'
import { useEffect, useMemo, useState, type ReactNode } from 'react'
import { Cable, ChevronDown, Database, Pencil, Plus, RotateCcw, Save, Settings2, Trash2, Undo2 } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { Button, Card, ConnectionNotice, ConsolePage, ErrorState, PageHeader, Select, Switch, TextInput } from '@/shared/ui'
import { ConfirmDialog, Modal } from '@/shared/components/structure'
import { maxOutputRetentionHours, outputSaveOptions, validOutputRetention, type OutputSaveMode } from '@/shared/domain/output-save'
import { StorageProfileEditor } from './storage-profile-editor'
import { createUUID } from '@/shared/domain/uuid'
import type { StoragePreset, StorageProfile, StorageProfileSecrets } from './storage-types'
import './page.css'

type Settings = {
  config_version: number
  storage_mode: 'LOCAL' | 'PROFILE'
  default_storage_profile_id: string | null
  storage_profiles: StorageProfile[]
  response_delivery_policy: 'REQUEST' | 'DEFAULT_URL' | 'DEFAULT_BASE64' | 'FORCE_URL' | 'FORCE_BASE64'
  default_output_format: 'NONE' | 'PNG' | 'JPEG' | 'WEBP'
  images_endpoint_protocol: 'MEDIA2API' | 'OPENAI'
  image_count_mode: 'NATIVE' | 'LOCAL'
  default_image_count: number
  max_image_count: number
  local_count_limit: number
  local_count_overflow_mode: 'TRUNCATE' | 'KEEP_ALL'
  output_format_mode: 'NATIVE' | 'LOCAL'
  response_format_mode: 'NATIVE' | 'LOCAL'
  upload_timeout_seconds: number
  upstream_timeout_seconds: number
  input_download_timeout_seconds: number
  sync_wait_timeout_seconds: number
  artifact_url_ttl_seconds: number
  output_save_mode: OutputSaveMode
  output_retention_hours?: number
  local_public_endpoint: string
  outbound_proxy_configured: boolean
  outbound_proxy_display: string
  outbound_proxy_url: string
  retry_enabled: boolean
  retry_status_codes: string
  retry_max_retries: number
  retry_route_preference: 'ORIGINAL_CHANNEL_FIRST' | 'OTHER_CHANNELS_FIRST' | 'PRIORITY_WEIGHT'
  cooldown_enabled: boolean
  cooldown_status_codes: string
  cooldown_seconds: number
  created_at?: string
  updated_at?: string
}

type SettingsTab = 'base' | 'storage' | 'retry'

const defaultRetryStatusCodes = '100-199,300-399,401-407,409-499,500-503,505-523,525-599'
const defaultCooldownStatusCodes = '401-407,423,429,500-503,505-523,525-599'

function validStatusExpression(value: string) {
  if (!value.trim()) return false
  return value.split(',').every(part => {
    const match = /^\s*(\d{3})\s*(?:-\s*(\d{3})\s*)?$/.exec(part)
    return !!match && Number(match[1]) >= 100 && Number(match[2] ?? match[1]) <= 599 && Number(match[1]) <= Number(match[2] ?? match[1])
  })
}

const initial: Settings = {
  config_version: 1,
  storage_mode: 'LOCAL',
  default_storage_profile_id: null,
  storage_profiles: [],
  response_delivery_policy: 'REQUEST',
  default_output_format: 'NONE',
  images_endpoint_protocol: 'MEDIA2API',
  image_count_mode: 'NATIVE', default_image_count: 1, max_image_count: 100, local_count_limit: 10, local_count_overflow_mode: 'TRUNCATE',
  output_format_mode: 'NATIVE', response_format_mode: 'NATIVE',
  upload_timeout_seconds: 60,
  upstream_timeout_seconds: 300,
  input_download_timeout_seconds: 120,
  sync_wait_timeout_seconds: 360,
  artifact_url_ttl_seconds: 900,
  output_save_mode: 'ON_DEMAND',
  output_retention_hours: 0,
  local_public_endpoint: 'http://localhost:8080',
  outbound_proxy_configured: false, outbound_proxy_display: '', outbound_proxy_url: '',
  retry_enabled: true, retry_status_codes: defaultRetryStatusCodes, retry_max_retries: 2,
  retry_route_preference: 'OTHER_CHANNELS_FIRST', cooldown_enabled: true,
  cooldown_status_codes: defaultCooldownStatusCodes, cooldown_seconds: 0,
}

const emptyProfileSecrets: StorageProfileSecrets = { access_key: '', secret_key: '' }

function normalizeSettings(value: Settings): Settings {
  const display = value.outbound_proxy_display || ''
  // Show the safe endpoint in the field, while proxyTouched keeps an untouched
  // value out of the write payload so credentials remain write-only.
  return {
    ...value,
    images_endpoint_protocol: value.images_endpoint_protocol || 'MEDIA2API',
    image_count_mode: value.image_count_mode || 'NATIVE',
    default_image_count: value.default_image_count || 1,
    max_image_count: value.max_image_count || 100,
    local_count_limit: value.local_count_limit || 10,
    local_count_overflow_mode: value.local_count_overflow_mode || 'TRUNCATE',
    output_format_mode: value.output_format_mode || 'NATIVE',
    response_format_mode: value.response_format_mode || 'NATIVE',
    upload_timeout_seconds: value.upload_timeout_seconds || 60,
    upstream_timeout_seconds: value.upstream_timeout_seconds || 300,
    input_download_timeout_seconds: value.input_download_timeout_seconds || 120,
    sync_wait_timeout_seconds: value.sync_wait_timeout_seconds || 360,
    outbound_proxy_display: display,
    outbound_proxy_url: display,
  }
}

function withStorageSelection(value: Settings, profileID: string | null): Settings {
  return {
    ...value,
    storage_mode: profileID === null ? 'LOCAL' : 'PROFILE',
    default_storage_profile_id: profileID,
  }
}

function settingsPayload(value: Settings, profiles: StorageProfile[], secretUpdates: Record<string, StorageProfileSecrets> = {}, outboundProxy?: string): Record<string, unknown> {
  const body: Record<string, unknown> = { ...value, config_version: value.config_version }
  delete body.outbound_proxy_configured; delete body.outbound_proxy_display; delete body.outbound_proxy_url; delete body.created_at; delete body.updated_at
  body.storage_profiles = profiles.map(profile => {
    const result: Record<string, unknown> = {
      id: profile.id, name: profile.name.trim(), provider: 'S3', endpoint: profile.endpoint.trim(),
      public_endpoint: profile.public_endpoint.trim(), bucket: profile.bucket.trim(), region: profile.region.trim(),
      secure: profile.secure, path_style: profile.path_style,
    }
    const secrets = secretUpdates[profile.id]
    if (secrets?.access_key.trim()) result.access_key = secrets.access_key.trim()
    if (secrets?.secret_key.trim()) result.secret_key = secrets.secret_key.trim()
    return result
  })
  if (value.storage_mode !== 'PROFILE') body.default_storage_profile_id = null
  if (outboundProxy !== undefined) body.outbound_proxy_url = outboundProxy.trim()
  return body
}

function inferStoragePreset(endpoint: string): StoragePreset {
  const value = endpoint.toLowerCase()
  if (value.includes('.r2.cloudflarestorage.com')) return 'R2'
  if (value.includes('myqcloud.com')) return 'COS'
  if (value.includes('aliyuncs.com')) return 'OSS'
  if (value.includes(':9000')) return 'MINIO'
  return 'CUSTOM'
}

function PrefGroup({ title, description, action, children }: { title: string; description?: string; action?: ReactNode; children: ReactNode }) {
  return <section className="m2-pref-group">
    <header className="m2-pref-group-head">
      <div className="m2-pref-group-copy">
        <h2>{title}</h2>
        {description && <p>{description}</p>}
      </div>
      {action && <div className="m2-pref-group-action">{action}</div>}
    </header>
    <div className="m2-pref-sheet">{children}</div>
  </section>
}

function PrefRow({ title, description, sub = false, controlSize = 'md', children }: { title: string; description?: string; sub?: boolean; controlSize?: 'sm' | 'md' | 'lg' | 'auto'; children: ReactNode }) {
  return <div className={`m2-pref-row${sub ? ' is-sub' : ''}`}>
    <div className="m2-pref-copy">
      <strong>{title}</strong>
      {description && <p>{description}</p>}
    </div>
    <div className={`m2-pref-control is-${controlSize}`}>{children}</div>
  </div>
}

function UnitNumberInput({ label, unit, value, min, max, onChange }: { label: string; unit: string; value: number | string; min: number; max: number; onChange: (raw: string) => void }) {
  return <div className="m2-unit-field">
    <TextInput
      aria-label={label}
      className="m2-unit-input"
      type="number"
      min={min}
      max={max}
      step={1}
      value={value}
      onChange={event => onChange(event.target.value)}
    />
    <span className="m2-unit-suffix" aria-hidden="true">{unit}</span>
  </div>
}

export function SettingsPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) {
    return <ConsolePage className="m2-settings-page"><PageHeader title="系统设置" description="全局协议、媒体交付、存储与容灾偏好。" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  }
  return <ConnectedSettings />
}

function ConnectedSettings() {
  const { api, sessionId } = useOperatorSession()
  const [settings, setSettings] = useState<Settings>(initial)
  const [savedSettings, setSavedSettings] = useState<Settings>(initial)
  const [activeTab, setActiveTab] = useState<SettingsTab>('base')
  const [retryCodesOpen, setRetryCodesOpen] = useState(false)
  const [cooldownCodesOpen, setCooldownCodesOpen] = useState(false)
  const [profileDialog, setProfileDialog] = useState<{ profile: StorageProfile; secrets: StorageProfileSecrets; preset: StoragePreset; isNew: boolean; dirty: boolean } | null>(null)
  const [profileDialogError, setProfileDialogError] = useState<string | null>(null)
  const [profileDialogSaving, setProfileDialogSaving] = useState(false)
  const [testingProfiles, setTestingProfiles] = useState<string[]>([])
  const [removeProfile, setRemoveProfile] = useState<StorageProfile | null>(null)
  const [proxyTouched, setProxyTouched] = useState(false)
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const notify = useToast()

  useEffect(() => {
    const controller = new AbortController()
    setLoading(true); setError(null)
    void api!.get<Settings>('/operator/v1/system-settings', controller.signal).then(value => {
      const normalized = normalizeSettings(value)
      setSettings(normalized)
      setSavedSettings(normalized)
      setProxyTouched(false)
    }).catch(value => {
      if (!controller.signal.aborted) setError(value instanceof Error ? value.message : '读取系统设置失败。')
    }).finally(() => { if (!controller.signal.aborted) setLoading(false) })
    return () => controller.abort()
  }, [api, sessionId])

  const isDirty = useMemo(() => {
    if (proxyTouched) return true
    return JSON.stringify(settingsPayload(settings, savedSettings.storage_profiles)) !== JSON.stringify(settingsPayload(savedSettings, savedSettings.storage_profiles))
  }, [proxyTouched, savedSettings, settings])

  function set<K extends keyof Settings>(key: K, value: Settings[K]) {
    setSettings(current => ({ ...current, [key]: value }))
  }

  function resetChanges() {
    setSettings(savedSettings)
    setProxyTouched(false)
    setError(null)
  }

  function openNewProfile() {
    setProfileDialogError(null)
    setProfileDialog({
      profile: { id: createUUID(), name: '', provider: 'S3', endpoint: '', public_endpoint: '', bucket: '', region: '', secure: true, path_style: false, access_key_configured: false, secret_key_configured: false, in_use: false },
      secrets: emptyProfileSecrets, preset: 'CUSTOM', isNew: true, dirty: false,
    })
  }

  function openEditProfile(profile: StorageProfile) {
    setProfileDialogError(null)
    setProfileDialog({ profile: { ...profile }, secrets: emptyProfileSecrets, preset: inferStoragePreset(profile.endpoint), isNew: false, dirty: false })
  }

  function updateProfile(patch: Partial<StorageProfile>) {
    setProfileDialog(current => current ? { ...current, profile: { ...current.profile, ...patch }, dirty: true } : current)
  }

  function updateProfileSecrets(secrets: StorageProfileSecrets) {
    setProfileDialog(current => current ? { ...current, secrets, dirty: true } : current)
  }

  function updateProfilePreset(preset: StoragePreset) {
    setProfileDialog(current => {
      if (!current) return current
      const defaults: Partial<StorageProfile> = preset === 'R2'
        ? { region: 'auto', secure: true, path_style: false }
        : preset === 'COS'
          ? { endpoint: 'https://cos.ap-guangzhou.myqcloud.com', region: 'ap-guangzhou', secure: true, path_style: false }
          : preset === 'OSS'
            ? { endpoint: 'https://oss-cn-hangzhou.aliyuncs.com', region: 'cn-hangzhou', secure: true, path_style: false }
            : preset === 'MINIO'
              ? { endpoint: 'http://127.0.0.1:9000', region: 'us-east-1', secure: false, path_style: true }
              : { endpoint: '', region: 'auto', secure: true, path_style: false }
      return { ...current, preset, profile: { ...current.profile, ...defaults }, dirty: true }
    })
  }

  async function persistStorageProfiles(profiles: StorageProfile[], secrets: Record<string, StorageProfileSecrets> = {}) {
    if (!api) throw new Error('管理 API 尚未连接。')
    const body = settingsPayload(savedSettings, profiles, secrets)
    return normalizeSettings(await api.put<Settings>('/operator/v1/system-settings', body))
  }

  async function testProfile(profile: StorageProfile) {
    if (!api || testingProfiles.includes(profile.id)) return
    setTestingProfiles(current => [...current, profile.id])
    try {
      const result = await api.post<{ message: string }>(`/operator/v1/system-settings/storage-profiles/${encodeURIComponent(profile.id)}/test`, undefined)
      if (!result?.message?.trim()) throw new Error('未收到有效的测试结果。')
      notify({ message: `${profile.name}：${result.message}` })
    } catch (value) {
      notify({ tone: 'error', message: `${profile.name} 测试失败：${value instanceof Error ? value.message : '未能完成存储测试。'}` })
    } finally {
      setTestingProfiles(current => current.filter(id => id !== profile.id))
    }
  }

  async function saveProfileDialog() {
    if (!profileDialog || !api) return
    const profile = { ...profileDialog.profile, name: profileDialog.profile.name.trim(), endpoint: profileDialog.profile.endpoint.trim(), bucket: profileDialog.profile.bucket.trim(), region: profileDialog.profile.region.trim() }
    if (!profile.name || !profile.endpoint || !profile.bucket) {
      setProfileDialogError('请填写配置名称、S3 Endpoint 和 Bucket。')
      return
    }
    if (/[<>]/.test(profile.endpoint)) {
      setProfileDialogError('Endpoint 不能包含模板占位符，请替换为实际地址。')
      return
    }
    setProfileDialogSaving(true); setProfileDialogError(null)
    const profiles = profileDialog.isNew
      ? [...savedSettings.storage_profiles, profile]
      : savedSettings.storage_profiles.map(item => item.id === profile.id ? profile : item)
    try {
      const updated = await persistStorageProfiles(profiles, { [profile.id]: profileDialog.secrets })
      setSavedSettings(updated)
      setSettings(current => ({ ...current, config_version: updated.config_version, storage_profiles: updated.storage_profiles }))
      setProfileDialog(null)
      notify({ message: '存储配置已保存。' })
    } catch (value) {
      setProfileDialogError(value instanceof Error ? value.message : '保存存储配置失败。')
    } finally { setProfileDialogSaving(false) }
  }

  async function confirmRemoveProfile() {
    if (!removeProfile || !api) return
    setSaving(true); setError(null)
    const profiles = savedSettings.storage_profiles.filter(item => item.id !== removeProfile.id)
    const base = savedSettings.default_storage_profile_id === removeProfile.id
      ? withStorageSelection(savedSettings, null)
      : savedSettings
    try {
      const updated = normalizeSettings(await api.put<Settings>('/operator/v1/system-settings', settingsPayload(base, profiles)))
      setSavedSettings(updated)
      setSettings(current => ({
        ...(current.default_storage_profile_id === removeProfile.id ? withStorageSelection(current, null) : current),
        config_version: updated.config_version,
        storage_profiles: updated.storage_profiles,
      }))
      setRemoveProfile(null)
      notify({ message: '存储配置已移除。已保存的媒体文件不会被删除。' })
    } catch (value) {
      setError(value instanceof Error ? value.message : '移除存储配置失败。')
    } finally { setSaving(false) }
  }

  async function save() {
    if (!api) return
    setSaving(true); setError(null)
    if (!validOutputRetention(settings.output_retention_hours ?? NaN)) { setError('图片保留时间应为 0–87600 的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.default_image_count) || settings.default_image_count < 1 || settings.default_image_count > 100) { setError('默认图片数量应为 1–100 的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.max_image_count) || settings.max_image_count < settings.default_image_count || settings.max_image_count > 100) { setError('最大图片数量应不小于默认图片数量，且不超过 100。'); setSaving(false); return }
    if (!Number.isInteger(settings.local_count_limit) || settings.local_count_limit < 1 || settings.local_count_limit > 100) { setError('本地数量上限应为 1–100 的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.upload_timeout_seconds) || settings.upload_timeout_seconds < 1 || settings.upload_timeout_seconds > 600) { setError('上传与转存超时应为 1–600 秒的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.upstream_timeout_seconds) || settings.upstream_timeout_seconds < 5 || settings.upstream_timeout_seconds > 1800) { setError('上游请求超时应为 5–1800 秒的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.input_download_timeout_seconds) || settings.input_download_timeout_seconds < 5 || settings.input_download_timeout_seconds > 600) { setError('参考图拉取超时应为 5–600 秒的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.sync_wait_timeout_seconds) || settings.sync_wait_timeout_seconds < 5 || settings.sync_wait_timeout_seconds > 1800) { setError('同步等待超时应为 5–1800 秒的整数。'); setSaving(false); return }
    if (!validStatusExpression(settings.retry_status_codes)) { setError('重试状态码格式不正确；使用逗号和范围，例如 429,500-503。'); setSaving(false); return }
    if (!validStatusExpression(settings.cooldown_status_codes)) { setError('冷却状态码格式不正确；使用逗号和范围，例如 429,500-503。'); setSaving(false); return }
    if (!Number.isInteger(settings.retry_max_retries) || settings.retry_max_retries < 0 || settings.retry_max_retries > 100) { setError('额外重试次数应为 0–100 的整数。'); setSaving(false); return }
    if (!Number.isInteger(settings.cooldown_seconds) || settings.cooldown_seconds < 0 || settings.cooldown_seconds > 86400) { setError('冷却时间应为 0–86400 秒的整数。'); setSaving(false); return }
    const body = settingsPayload(settings, savedSettings.storage_profiles, {}, proxyTouched ? settings.outbound_proxy_url : undefined)
    try {
      const updated = await api.put<Settings>('/operator/v1/system-settings', body)
      const normalized = normalizeSettings(updated)
      setSettings(normalized); setSavedSettings(normalized); setProxyTouched(false)
      notify({ message: '设置已保存。代理和存储配置应用于新请求，重试与冷却设置应用于新任务。' })
    } catch (value) {
      setError(value instanceof Error ? value.message : '保存系统设置失败。')
    } finally { setSaving(false) }
  }

  const selectedStorageValue = settings.storage_mode === 'PROFILE' && settings.default_storage_profile_id
    ? `PROFILE:${settings.default_storage_profile_id}`
    : 'LOCAL'
  const configuredProfiles = settings.storage_profiles
  const storageOptions = [
    { value: 'LOCAL', label: '本地磁盘' },
    ...configuredProfiles.map(profile => ({ value: `PROFILE:${profile.id}`, label: profile.name || '未命名存储' })),
  ]
  const retryCodesCustom = settings.retry_status_codes !== defaultRetryStatusCodes
  const cooldownCodesCustom = settings.cooldown_status_codes !== defaultCooldownStatusCodes
  const showRetryCodes = retryCodesOpen || !validStatusExpression(settings.retry_status_codes)
  const showCooldownCodes = cooldownCodesOpen || !validStatusExpression(settings.cooldown_status_codes)

  return <ConsolePage className="m2-settings-page">
    <PageHeader
      title="系统设置"
      description="全站共用的媒体结果、返回方式和存储策略。"
      actions={<div className="m2-settings-header-actions">
        {isDirty && !loading && <>
          <span className="m2-settings-dirty-pill" role="status"><i aria-hidden="true" />未保存更改</span>
          <Button type="button" variant="quiet" size="sm" onClick={resetChanges} disabled={saving}><Undo2 size={14} />放弃</Button>
        </>}
        <Button variant="primary" onClick={() => void save()} disabled={loading || saving}><Save size={15} />{saving ? '保存中…' : '保存设置'}</Button>
      </div>}
    />
    {error && <ErrorState message={error} onRetry={() => window.location.reload()} />}
    {loading ? <Card><p className="m2-loading">正在读取系统设置…</p></Card> : <>
      <nav className="m2-settings-tabs" aria-label="系统设置分类">
        <button type="button" className={activeTab === 'base' ? 'is-active' : ''} onClick={() => setActiveTab('base')}><Settings2 size={15} />基础配置</button>
        <button type="button" className={activeTab === 'storage' ? 'is-active' : ''} onClick={() => setActiveTab('storage')}><Database size={15} />存储配置</button>
        <button type="button" className={activeTab === 'retry' ? 'is-active' : ''} onClick={() => setActiveTab('retry')}><RotateCcw size={15} />重试与冷却</button>
      </nav>

      {activeTab === 'base' ? <div className="m2-settings-stack">
        <PrefGroup title="接入与网络">
          <PrefRow title="OpenAI 默认协议" description="客户端未携带协议请求头时，/v1/images/* 默认使用的解析标准。" controlSize="lg">
            <Select aria-label="OpenAI 默认协议" value={settings.images_endpoint_protocol} onValueChange={value => set('images_endpoint_protocol', value as Settings['images_endpoint_protocol'])} options={[{ value: 'MEDIA2API', label: 'M2A OpenAI（推荐）' }, { value: 'OPENAI', label: 'OpenAI 官方（严格）' }]} />
          </PrefRow>
          <PrefRow title="全局代理" description="已保存地址会直接显示；输入新地址并保存即可替换，清空并保存会移除代理。" controlSize="lg">
            <TextInput className="m2-mono-input" aria-label="全局代理" autoComplete="off" value={settings.outbound_proxy_url} onChange={event => { setProxyTouched(true); set('outbound_proxy_url', event.target.value) }} placeholder="http://127.0.0.1:7890" />
          </PrefRow>
        </PrefGroup>

        <PrefGroup title="默认媒体策略" description="单渠道选「跟随系统」时继承此处规则；流式与 Gemini 原生接口固定按协议格式交付。">
          <PrefRow title="图片数量处理" description="原生模式直接向支持的上游透传 n；本地模式由网关循环调用凑够张数。" controlSize="md">
            <Select aria-label="图片数量处理" value={settings.image_count_mode} onValueChange={value => set('image_count_mode', value as Settings['image_count_mode'])} options={[{ value: 'NATIVE', label: '跟随上游原生' }, { value: 'LOCAL', label: 'Media2API 本地处理' }]} />
          </PrefRow>
          {settings.image_count_mode === 'LOCAL' && <>
            <PrefRow sub title="默认图片数量" description="客户端未传 n 时的默认生成张数（1–100）。" controlSize="sm">
              <UnitNumberInput label="默认图片数量" unit="张" min={1} max={100} value={settings.default_image_count} onChange={raw => set('default_image_count', Number(raw))} />
            </PrefRow>
            <PrefRow sub title="最大图片数量" description="单次请求允许的最大目标张数（1–100）。" controlSize="sm">
              <UnitNumberInput label="最大图片数量" unit="张" min={1} max={100} value={settings.max_image_count} onChange={raw => set('max_image_count', Number(raw))} />
            </PrefRow>
            <PrefRow sub title="本地数量上限" description="网关自动循环补齐的最高张数上限（1–100）。" controlSize="sm">
              <UnitNumberInput label="本地数量上限" unit="张" min={1} max={100} value={settings.local_count_limit} onChange={raw => set('local_count_limit', Number(raw))} />
            </PrefRow>
            <PrefRow sub title="超出目标张数处理" description="当上游单次返回图片数超过目标张数时的处理方式。" controlSize="md">
              <Select aria-label="超出目标张数处理" value={settings.local_count_overflow_mode} onValueChange={value => set('local_count_overflow_mode', value as Settings['local_count_overflow_mode'])} options={[{ value: 'TRUNCATE', label: '截断至目标张数' }, { value: 'KEEP_ALL', label: '保留全部图片' }]} />
            </PrefRow>
          </>}

          <PrefRow title="图片格式处理" description="原生模式原样交付上游图片编码；本地模式由网关转换为 PNG、JPEG 或 WebP。" controlSize="md">
            <Select aria-label="图片格式处理" value={settings.output_format_mode} onValueChange={value => set('output_format_mode', value as Settings['output_format_mode'])} options={[{ value: 'NATIVE', label: '跟随上游原生' }, { value: 'LOCAL', label: 'Media2API 本地处理' }]} />
          </PrefRow>
          {settings.output_format_mode === 'LOCAL' && (
            <PrefRow sub title="本地输出格式" description="客户端未传 output_format 时的默认转码格式；传参时按客户端请求转码。" controlSize="md">
              <Select aria-label="本地输出格式" value={settings.default_output_format} onValueChange={value => set('default_output_format', value as Settings['default_output_format'])} options={[{ value: 'NONE', label: '按请求决定' }, { value: 'PNG', label: 'PNG' }, { value: 'JPEG', label: 'JPEG' }, { value: 'WEBP', label: 'WebP' }]} />
            </PrefRow>
          )}

          <PrefRow title="响应格式处理" description="遵循协议按客户端请求与协议默认返回（一致直接直通）；本地模式统一指定 URL 或 Base64。" controlSize="md">
            <Select aria-label="响应格式处理" value={settings.response_format_mode} onValueChange={value => set('response_format_mode', value as Settings['response_format_mode'])} options={[{ value: 'NATIVE', label: '遵循协议原生' }, { value: 'LOCAL', label: 'Media2API 本地处理' }]} />
          </PrefRow>
          {settings.response_format_mode === 'LOCAL' && (
            <PrefRow sub title="本地默认返回方式" description="「默认」仅在未传参时生效；「强制」覆盖客户端传参。" controlSize="md">
              <Select aria-label="本地默认返回方式" value={settings.response_delivery_policy} onValueChange={value => set('response_delivery_policy', value as Settings['response_delivery_policy'])} options={[{ value: 'REQUEST', label: '按请求决定' }, { value: 'DEFAULT_URL', label: '默认返回 URL' }, { value: 'DEFAULT_BASE64', label: '默认返回 Base64' }, { value: 'FORCE_URL', label: '强制返回 URL' }, { value: 'FORCE_BASE64', label: '强制返回 Base64' }]} />
            </PrefRow>
          )}
        </PrefGroup>

        <PrefGroup title="运行超时" description="修改保存后约 5 秒生效；前置反向代理超时需大于同步等待超时。">
          <div className="m2-pref-quad">
            <div className="m2-pref-quad-cell">
              <div className="m2-pref-copy">
                <strong>同步等待超时</strong>
                <p>客户端最长等待（默认 360）</p>
              </div>
              <UnitNumberInput label="同步等待超时（秒）" unit="秒" min={5} max={1800} value={settings.sync_wait_timeout_seconds} onChange={raw => set('sync_wait_timeout_seconds', Number(raw))} />
            </div>
            <div className="m2-pref-quad-cell">
              <div className="m2-pref-copy">
                <strong>上游请求超时</strong>
                <p>单次请求上游（默认 300）</p>
              </div>
              <UnitNumberInput label="上游请求超时（秒）" unit="秒" min={5} max={1800} value={settings.upstream_timeout_seconds} onChange={raw => set('upstream_timeout_seconds', Number(raw))} />
            </div>
            <div className="m2-pref-quad-cell">
              <div className="m2-pref-copy">
                <strong>参考图拉取超时</strong>
                <p>下载外部参考图（默认 120）</p>
              </div>
              <UnitNumberInput label="参考图拉取超时（秒）" unit="秒" min={5} max={600} value={settings.input_download_timeout_seconds} onChange={raw => set('input_download_timeout_seconds', Number(raw))} />
            </div>
            <div className="m2-pref-quad-cell">
              <div className="m2-pref-copy">
                <strong>上传与转存超时</strong>
                <p>写入本地或云存储（默认 60）</p>
              </div>
              <UnitNumberInput label="上传与转存超时（秒）" unit="秒" min={1} max={600} value={settings.upload_timeout_seconds} onChange={raw => set('upload_timeout_seconds', Number(raw))} />
            </div>
          </div>
        </PrefGroup>
      </div> : activeTab === 'storage' ? <div className="m2-settings-stack">
        <PrefGroup title="保存策略与公开访问" description="控制生成图片何时落盘保存、默认写入位置及签名链接有效期。">
          <PrefRow title="默认保存方式" description={settings.output_save_mode === 'ON_DEMAND' ? '仅在异步任务或格式转换需要时落盘保存，直通结果不占存储。' : '每张生成结果均落盘保存。'} controlSize="md">
            <Select aria-label="默认保存方式" value={settings.output_save_mode} options={outputSaveOptions} onValueChange={value => setSettings(current => ({ ...current, output_save_mode: value as OutputSaveMode, output_retention_hours: current.output_retention_hours ?? 0 }))} />
          </PrefRow>
          <PrefRow title="默认存储" description="需要落盘保存图片时默认写入的目标位置。" controlSize="md">
            <Select aria-label="默认存储" value={selectedStorageValue} onValueChange={value => setSettings(current => withStorageSelection(current, value === 'LOCAL' ? null : value.slice('PROFILE:'.length)))} options={storageOptions} />
          </PrefRow>
          <PrefRow title="平台媒体公开地址" description="本地磁盘模式对外拼接图片链接的公网根地址。" controlSize="lg">
            <TextInput className="m2-mono-input" aria-label="平台媒体公开地址" value={settings.local_public_endpoint} onChange={event => set('local_public_endpoint', event.target.value)} placeholder="http://localhost:8080" />
          </PrefRow>
          <PrefRow title="图片保留时间" description="填 0 表示永久保留，大于 0 到期自动清理已保存文件。" controlSize="sm">
            <UnitNumberInput label="图片保留时间（小时）" unit="小时" min={0} max={maxOutputRetentionHours} value={settings.output_retention_hours ?? ''} onChange={raw => set('output_retention_hours', raw === '' ? undefined : Number(raw))} />
          </PrefRow>
          <PrefRow title="平台链接有效期" description="平台签名链接有效时长，不含上游直链。" controlSize="sm">
            <UnitNumberInput label="平台链接有效期（秒）" unit="秒" min={1} max={604800} value={settings.artifact_url_ttl_seconds} onChange={raw => set('artifact_url_ttl_seconds', Number(raw))} />
          </PrefRow>
        </PrefGroup>

        <PrefGroup
          title="云存储服务（S3 兼容）"
          description="支持 Cloudflare R2、腾讯云 COS、阿里云 OSS、MinIO 及自定义 S3。"
          action={<Button type="button" variant="secondary" size="sm" onClick={openNewProfile}><Plus size={14} />添加存储</Button>}
        >
          {configuredProfiles.length > 0 ? <div className="m2-storage-profile-list">{configuredProfiles.map(profile => {
            const testing = testingProfiles.includes(profile.id)
            return <article className="m2-storage-profile-row" key={profile.id}>
              <span className="m2-storage-profile-row-icon"><Database size={16} /></span>
              <div className="m2-storage-profile-row-main"><div className="m2-storage-profile-row-title"><strong title={profile.name}>{profile.name || '未命名存储'}</strong><span>S3 兼容</span>{profile.in_use && <span className="m2-storage-profile-in-use">正在使用</span>}</div><p title={profile.endpoint}>{profile.endpoint || '未填写 Endpoint'}{profile.bucket ? ` / ${profile.bucket}` : ''}</p></div>
              <div className="m2-storage-profile-row-actions">
                <Button type="button" variant="secondary" size="sm" disabled={saving || testing} onClick={() => openEditProfile(profile)}><Pencil size={14} />编辑</Button>
                <Button type="button" variant="secondary" size="sm" title="测试此存储配置的对象写入、读取和删除权限" disabled={saving || testing} onClick={() => void testProfile(profile)}><Cable size={14} />{testing ? '测试中…' : '测试'}</Button>
                <Button type="button" variant="quiet" size="icon" aria-label={`移除 ${profile.name || '存储配置'}`} title={profile.in_use ? '已有媒体引用，不能移除' : '移除配置'} disabled={saving || testing || profile.in_use} onClick={() => setRemoveProfile(profile)}><Trash2 size={15} /></Button>
              </div>
            </article>})}</div> : <div className="m2-storage-profile-empty">
            <Database size={18} />
            <div>
              <strong>尚未配置云存储服务</strong>
              <p>点击右上角「添加存储」即可按厂商预设快速接入。</p>
            </div>
          </div>}
        </PrefGroup>
      </div> : <div className="m2-settings-stack">
        <PrefGroup title="失败自动重试" description="仅在上游尚未受理请求、确认无重复扣费风险时触发；连接中断结果不明时先后台核对。">
          <PrefRow title="启用失败自动重试" description="遇到上游临时错误状态码时，自动切换渠道或重发请求。" controlSize="auto">
            <Switch checked={settings.retry_enabled} label="启用失败重试" onChange={value => set('retry_enabled', value)} />
          </PrefRow>
          {settings.retry_enabled && <>
            <PrefRow title="额外重试次数" description="首次请求失败后最多再尝试的次数（0–100）。" controlSize="sm">
              <UnitNumberInput label="额外重试次数" unit="次" min={0} max={100} value={settings.retry_max_retries} onChange={raw => set('retry_max_retries', Number(raw))} />
            </PrefRow>
            <PrefRow title="重试渠道顺序" description="优先切换至其它可用渠道，或留在原渠道重试。" controlSize="md">
              <Select aria-label="重试渠道顺序" value={settings.retry_route_preference} onValueChange={value => set('retry_route_preference', value as Settings['retry_route_preference'])} options={[
                { value: 'OTHER_CHANNELS_FIRST', label: '其它渠道优先' },
                { value: 'ORIGINAL_CHANNEL_FIRST', label: '原渠道优先' },
                { value: 'PRIORITY_WEIGHT', label: '按优先级和权重' },
              ]} />
            </PrefRow>
            <div className="m2-pref-disclosure">
              <div className="m2-pref-row">
                <div className="m2-pref-copy">
                  <strong>触发重试的 HTTP 状态码</strong>
                  <p>默认覆盖 429 限流、4xx 前置拒绝与 5xx 服务端异常。</p>
                </div>
                <div className="m2-pref-disclosure-actions">
                  <span className={`m2-pref-rule-pill${retryCodesCustom ? ' is-custom' : ''}`}>{retryCodesCustom ? '已自定义' : '默认规则'}</span>
                  <Button type="button" variant="quiet" size="sm" aria-expanded={showRetryCodes} onClick={() => setRetryCodesOpen(current => !current)}>
                    <span>{showRetryCodes ? '收起' : '自定义'}</span>
                    <ChevronDown size={14} className={`m2-pref-chevron${showRetryCodes ? ' is-open' : ''}`} />
                  </Button>
                </div>
              </div>
              {showRetryCodes && <div className="m2-pref-disclosure-body">
                <div className="m2-settings-status-row">
                  <TextInput className="m2-mono-input" aria-label="允许重试的上游 HTTP 状态码" value={settings.retry_status_codes} aria-invalid={!validStatusExpression(settings.retry_status_codes)} onChange={event => set('retry_status_codes', event.target.value)} />
                  {retryCodesCustom && <Button type="button" variant="secondary" size="sm" onClick={() => set('retry_status_codes', defaultRetryStatusCodes)}>恢复默认</Button>}
                </div>
                <small>使用英文逗号分隔单个状态码或区间，例如 429,500-503。</small>
              </div>}
            </div>
          </>}
        </PrefGroup>

        <PrefGroup title="渠道失败冷却" description="当渠道或密钥命中限流或异常状态码时，冷却期内新请求自动绕开该渠道。">
          <PrefRow title="启用渠道失败冷却" description="临时隔离连续异常渠道，优先将流量调度至健康渠道。" controlSize="auto">
            <Switch checked={settings.cooldown_enabled} label="启用失败冷却" onChange={value => set('cooldown_enabled', value)} />
          </PrefRow>
          {settings.cooldown_enabled && <>
            <PrefRow title="冷却时间" description="填 0 使用阶梯自动退避；上游返回 Retry-After 时取更长值。" controlSize="sm">
              <UnitNumberInput label="冷却时间（秒）" unit="秒" min={0} max={86400} value={settings.cooldown_seconds} onChange={raw => set('cooldown_seconds', Number(raw))} />
            </PrefRow>
            <div className="m2-pref-disclosure">
              <div className="m2-pref-row">
                <div className="m2-pref-copy">
                  <strong>触发冷却的 HTTP 状态码</strong>
                  <p>默认包含 401–407 鉴权异常、429 限流与 5xx 服务端异常。</p>
                </div>
                <div className="m2-pref-disclosure-actions">
                  <span className={`m2-pref-rule-pill${cooldownCodesCustom ? ' is-custom' : ''}`}>{cooldownCodesCustom ? '已自定义' : '默认规则'}</span>
                  <Button type="button" variant="quiet" size="sm" aria-expanded={showCooldownCodes} onClick={() => setCooldownCodesOpen(current => !current)}>
                    <span>{showCooldownCodes ? '收起' : '自定义'}</span>
                    <ChevronDown size={14} className={`m2-pref-chevron${showCooldownCodes ? ' is-open' : ''}`} />
                  </Button>
                </div>
              </div>
              {showCooldownCodes && <div className="m2-pref-disclosure-body">
                <div className="m2-settings-status-row">
                  <TextInput className="m2-mono-input" aria-label="触发冷却的上游 HTTP 状态码" value={settings.cooldown_status_codes} aria-invalid={!validStatusExpression(settings.cooldown_status_codes)} onChange={event => set('cooldown_status_codes', event.target.value)} />
                  {cooldownCodesCustom && <Button type="button" variant="secondary" size="sm" onClick={() => set('cooldown_status_codes', defaultCooldownStatusCodes)}>恢复默认</Button>}
                </div>
                <small>使用英文逗号分隔状态码或区间，例如 401-407,429,500-503。</small>
              </div>}
            </div>
          </>}
        </PrefGroup>
      </div>}
    </>}
    <Modal
      open={!!profileDialog}
      title={profileDialog?.isNew ? '添加云存储' : '编辑云存储'}
      description="所有云存储统一使用 S3 兼容接口；预设只提供常用参数起点。"
      onClose={() => { setProfileDialog(null); setProfileDialogError(null) }}
      width="min(680px, 100vw)"
      className="m2-storage-profile-dialog"
      busy={profileDialogSaving}
      dirty={profileDialog?.dirty}
      footer={<div className="m2-dialog-actions"><Button type="button" variant="secondary" onClick={() => { setProfileDialog(null); setProfileDialogError(null) }} disabled={profileDialogSaving}>取消</Button><Button type="button" variant="primary" onClick={() => void saveProfileDialog()} disabled={profileDialogSaving}>{profileDialogSaving ? '保存中…' : profileDialog?.isNew ? '添加并保存' : '保存配置'}</Button></div>}
    >
      {profileDialog && <div className="m2-storage-profile-dialog-content">
        {profileDialogError && <p className="m2-storage-profile-dialog-error" role="alert">{profileDialogError}</p>}
        <StorageProfileEditor
          profile={profileDialog.profile}
          secrets={profileDialog.secrets}
          preset={profileDialog.preset}
          disabled={profileDialogSaving}
          onChange={updateProfile}
          onSecretsChange={updateProfileSecrets}
          onPresetChange={updateProfilePreset}
        />
      </div>}
    </Modal>
    <ConfirmDialog
      open={!!removeProfile}
      title="移除云存储配置？"
      description={removeProfile ? `确定移除「${removeProfile.name}」？已保存的媒体文件不会被删除。` : undefined}
      cancelLabel="取消"
      confirmLabel={saving ? '移除中…' : '移除配置'}
      danger
      onClose={() => setRemoveProfile(null)}
      onConfirm={() => void confirmRemoveProfile()}
    />
  </ConsolePage>
}
