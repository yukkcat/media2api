import { useToast } from '@/shared/components/toasts'
import { useEffect, useState } from 'react'
import { Cable, Clock, Database, LockKeyhole, Pencil, Plus, RotateCcw, Save, Settings2, ShieldAlert, Trash2 } from 'lucide-react'
import { useOperatorSession } from '@/app/session'
import { Button, Card, ConnectionNotice, ConsolePage, ErrorState, Field, PageHeader, Select, Switch, TextInput } from '@/shared/ui'
import { ConfirmDialog, Modal } from '@/shared/components/structure'
import { maxOutputRetentionHours, onDemandHint, outputSaveOptions, validOutputRetention, type OutputSaveMode } from '@/shared/domain/output-save'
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

export function SettingsPage({ onConnect }: { onConnect: () => void }) {
  const session = useOperatorSession()
  if (!session.connected || !session.tenant) {
    return <ConsolePage className="m2-settings-page"><PageHeader title="系统设置" description="配置媒体返回、存储和重试策略。" /><ConnectionNotice onConnect={onConnect} /></ConsolePage>
  }
  return <ConnectedSettings />
}

function ConnectedSettings() {
  const { api, sessionId } = useOperatorSession()
  const [settings, setSettings] = useState<Settings>(initial)
  const [savedSettings, setSavedSettings] = useState<Settings>(initial)
  const [activeTab, setActiveTab] = useState<SettingsTab>('base')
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

  function set<K extends keyof Settings>(key: K, value: Settings[K]) {
    setSettings(current => ({ ...current, [key]: value }))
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

  return <ConsolePage className="m2-settings-page">
    <PageHeader title="系统设置" description="全站共用的媒体结果、返回方式和存储策略。" actions={<Button variant="primary" onClick={() => void save()} disabled={loading || saving}><Save size={15} />{saving ? '保存中…' : '保存设置'}</Button>} />
    {error && <ErrorState message={error} onRetry={() => window.location.reload()} />}
    {loading ? <Card><p className="m2-loading">正在读取系统设置…</p></Card> : <>
      <nav className="m2-settings-tabs" aria-label="系统设置分类">
        <button type="button" className={activeTab === 'base' ? 'is-active' : ''} onClick={() => setActiveTab('base')}><Settings2 size={15} />基础配置</button>
        <button type="button" className={activeTab === 'storage' ? 'is-active' : ''} onClick={() => setActiveTab('storage')}><Database size={15} />存储配置</button>
        <button type="button" className={activeTab === 'retry' ? 'is-active' : ''} onClick={() => setActiveTab('retry')}><RotateCcw size={15} />重试与冷却</button>
      </nav>

      {activeTab === 'base' ? <>
        <Card className="m2-settings-card">
        <div className="m2-settings-card-head"><span className="m2-settings-icon"><Settings2 size={17} /></span><div><h2>基础配置</h2><p>图片参数处理方式和统一网络出口。</p></div></div>
        <div className="m2-settings-card-body">
          <div className="m2-settings-fields">
            <div className="m2-settings-field-wide"><Field label="全局代理" hint="已保存地址会直接显示；输入新地址并保存即可替换，清空并保存会移除代理。"><div className="m2-settings-proxy-field"><TextInput aria-label="全局代理" autoComplete="off" value={settings.outbound_proxy_url} onChange={event => { setProxyTouched(true); set('outbound_proxy_url', event.target.value) }} placeholder="http://127.0.0.1:7890" /></div></Field></div>
            <Field label="OpenAI 默认协议" hint="未显式携带协议请求头时，OpenAI 兼容接口默认按此处所选协议解析（M2A 扩展或官方严格模式）。"><Select aria-label="OpenAI 默认协议" value={settings.images_endpoint_protocol} onValueChange={value => set('images_endpoint_protocol', value as Settings['images_endpoint_protocol'])} options={[{ value: 'MEDIA2API', label: 'M2A OpenAI（默认，兼容官方并支持 URL 与扩展参数）' }, { value: 'OPENAI', label: 'OpenAI 官方（严格模式）' }]} /></Field>
            <Field label="图片数量处理" hint="原生模式由上游映射成图数量；本地模式按目标张数逐次生成并汇总。"><Select aria-label="图片数量处理" value={settings.image_count_mode} onValueChange={value => set('image_count_mode', value as Settings['image_count_mode'])} options={[{ value: 'NATIVE', label: '跟随上游原生' }, { value: 'LOCAL', label: 'Media2API 本地处理' }]} /></Field>
            {settings.image_count_mode === 'LOCAL' && <>
              <Field label="默认图片数量" hint="本地处理且客户端未指定成图数量时使用，范围 1–100。"><TextInput aria-label="默认图片数量" type="number" min={1} max={100} step={1} value={settings.default_image_count} onChange={event => set('default_image_count', Number(event.target.value))} /></Field>
              <Field label="最大图片数量" hint="限制一条客户任务的目标张数，范围 1–100。"><TextInput aria-label="最大图片数量" type="number" min={1} max={100} step={1} value={settings.max_image_count} onChange={event => set('max_image_count', Number(event.target.value))} /></Field>
              <Field label="本地数量上限" hint="平台逐次生成并汇总，目标张数不超过此上限；范围 1–100。"><TextInput aria-label="本地数量上限" type="number" min={1} max={100} step={1} value={settings.local_count_limit} onChange={event => set('local_count_limit', Number(event.target.value))} /></Field>
              <Field label="超出目标张数处理" hint="当上游单次或累计返回图片多于目标张数时的处理方式。"><Select aria-label="超出目标张数处理" value={settings.local_count_overflow_mode} onValueChange={value => set('local_count_overflow_mode', value as Settings['local_count_overflow_mode'])} options={[{ value: 'TRUNCATE', label: '截断至目标张数（默认）' }, { value: 'KEEP_ALL', label: '保留上游多返回的全部图片' }]} /></Field>
            </>}
            <Field label="图片格式处理" hint="原生模式由上游映射编码要求；本地模式转换实际图片，适用于支持编码选择的下游。"><Select aria-label="图片格式处理" value={settings.output_format_mode} onValueChange={value => set('output_format_mode', value as Settings['output_format_mode'])} options={[{ value: 'NATIVE', label: '跟随上游原生' }, { value: 'LOCAL', label: 'Media2API 本地处理' }]} /></Field>
            {settings.output_format_mode === 'LOCAL' && <Field label="本地输出格式" hint="按请求决定时，有 output_format 就转换为请求格式；未指定时保留上游原格式。"><Select aria-label="本地输出格式" value={settings.default_output_format} onValueChange={value => set('default_output_format', value as Settings['default_output_format'])} options={[{ value: 'NONE', label: '按请求决定' }, { value: 'PNG', label: 'PNG' }, { value: 'JPEG', label: 'JPEG' }, { value: 'WEBP', label: 'WebP' }]} /></Field>}
            <Field label="响应格式处理" hint="适用于允许选择 URL/Base64 的下游；固定格式和流式响应遵循协议。统一异步取图沿用任务设置。"><Select aria-label="响应格式处理" value={settings.response_format_mode} onValueChange={value => set('response_format_mode', value as Settings['response_format_mode'])} options={[{ value: 'NATIVE', label: '遵循协议原生' }, { value: 'LOCAL', label: 'Media2API 本地处理' }]} /></Field>
            {settings.response_format_mode === 'LOCAL' && <Field label="本地默认返回方式" hint="请求未指定 response_format 时使用；强制模式会覆盖请求。"><Select aria-label="本地默认返回方式" value={settings.response_delivery_policy} onValueChange={value => set('response_delivery_policy', value as Settings['response_delivery_policy'])} options={[{ value: 'REQUEST', label: '按请求决定' }, { value: 'DEFAULT_URL', label: '默认返回 URL' }, { value: 'DEFAULT_BASE64', label: '默认返回 Base64' }, { value: 'FORCE_URL', label: '强制返回 URL' }, { value: 'FORCE_BASE64', label: '强制返回 Base64' }]} /></Field>}
          </div>
          <div className="m2-settings-note"><LockKeyhole size={15} /><span>三项独立设置；渠道明确选择优先于系统默认，仅对下游支持的参数语义生效。</span></div>
        </div>
        </Card>
        <Card className="m2-settings-card">
          <div className="m2-settings-card-head"><span className="m2-settings-icon"><Clock size={17} /></span><div><h2>运行超时</h2><p>控制上游生图请求、同步响应等待、外部参考图下载和对象存储上传超时；保存后约 5 秒内对新任务生效。</p></div></div>
          <div className="m2-settings-card-body">
            <div className="m2-settings-fields">
              <Field label="上游请求超时（秒）" hint="单次请求上游渠道接口的 HTTP 超时上限，范围 5–1800 秒（默认 300 秒）。">
                <TextInput aria-label="上游请求超时（秒）" type="number" min={5} max={1800} step={1} value={settings.upstream_timeout_seconds} onChange={event => set('upstream_timeout_seconds', Number(event.target.value))} />
              </Field>
              <Field label="同步等待超时（秒）" hint="客户端调用同步生图接口时网关等待完成的最长时间，超时返回 504 但后台任务继续；范围 5–1800 秒（默认 360 秒）。">
                <TextInput aria-label="同步等待超时（秒）" type="number" min={5} max={1800} step={1} value={settings.sync_wait_timeout_seconds} onChange={event => set('sync_wait_timeout_seconds', Number(event.target.value))} />
              </Field>
              <Field label="参考图拉取超时（秒）" hint="拉取外部输入参考图 URL 的单次超时上限，范围 5–600 秒（默认 120 秒）。">
                <TextInput aria-label="参考图拉取超时（秒）" type="number" min={5} max={600} step={1} value={settings.input_download_timeout_seconds} onChange={event => set('input_download_timeout_seconds', Number(event.target.value))} />
              </Field>
              <Field label="上传与转存超时（秒）" hint="API 接收输入图片与 Worker 落盘或上传云存储共用的超时上限，范围 1–600 秒（默认 60 秒）。">
                <TextInput aria-label="上传与转存超时（秒）" type="number" min={1} max={600} step={1} value={settings.upload_timeout_seconds} onChange={event => set('upload_timeout_seconds', Number(event.target.value))} />
              </Field>
            </div>
          </div>
        </Card>
      </> : activeTab === 'storage' ? <Card className="m2-settings-card m2-settings-storage-card">
        <div className="m2-settings-card-head"><span className="m2-settings-icon"><Database size={17} /></span><div><h2>存储配置</h2><p>配置默认存储位置和媒体保存策略。</p></div></div>
        <div className="m2-settings-card-body">
          <div className="m2-settings-fields">
            <Field label="默认保存方式" hint={settings.output_save_mode === 'ON_DEMAND' ? onDemandHint : '渠道默认使用此方式；修改仅影响新任务。'}>
              <Select aria-label="默认保存方式" value={settings.output_save_mode} options={outputSaveOptions} onValueChange={value => setSettings(current => ({ ...current, output_save_mode: value as OutputSaveMode, output_retention_hours: current.output_retention_hours ?? 0 }))} />
            </Field>
            <Field label="图片保留时间（小时）" hint="填 0 表示不自动删除；其他值到期后自动清理。">
              <TextInput aria-label="图片保留时间（小时）" type="number" step={1} min={0} max={maxOutputRetentionHours} value={settings.output_retention_hours ?? ''} onChange={event => set('output_retention_hours', event.target.value === '' ? undefined : Number(event.target.value))} />
            </Field>
            <Field label="默认存储" hint="选择实际写入图片时使用的位置。"><Select aria-label="默认存储" value={selectedStorageValue} onValueChange={value => setSettings(current => withStorageSelection(current, value === 'LOCAL' ? null : value.slice('PROFILE:'.length)))} options={storageOptions} /></Field>
            <Field label="平台媒体公开地址" hint="本地图片链接使用的 API 地址，需能被调用方访问；此处不是云存储 CDN 地址。"><TextInput value={settings.local_public_endpoint} onChange={event => set('local_public_endpoint', event.target.value)} placeholder="http://localhost:8080" /></Field>
            <Field label="上传超时（秒）" hint="API 接收参考图和 Worker 保存结果共用。"><TextInput type="number" min={1} max={600} value={settings.upload_timeout_seconds} onChange={event => set('upload_timeout_seconds', Number(event.target.value))} /></Field>
            <Field label="平台链接有效期（秒）" hint="控制平台生成的链接有效期；上游原链接的有效期由上游决定。"><TextInput type="number" min={1} max={604800} value={settings.artifact_url_ttl_seconds} onChange={event => set('artifact_url_ttl_seconds', Number(event.target.value))} /></Field>
          </div>
          <div className="m2-storage-profiles-heading"><div><h3>已保存的云存储</h3><p>添加、编辑操作在弹窗中完成；所有服务统一按 S3 兼容配置保存。</p></div><Button type="button" variant="secondary" size="sm" onClick={openNewProfile}><Plus size={14} />添加存储</Button></div>
          <p className="m2-settings-help">选择厂商预设可自动填入 Region 和寻址建议；Endpoint、Bucket、访问密钥按服务商控制台填写。</p>
          {configuredProfiles.length > 0 ? <div className="m2-storage-profile-list">{configuredProfiles.map(profile => {
            const testing = testingProfiles.includes(profile.id)
            return <article className="m2-storage-profile-row" key={profile.id}>
            <span className="m2-storage-profile-row-icon"><Database size={16} /></span>
            <div className="m2-storage-profile-row-main"><div className="m2-storage-profile-row-title"><strong title={profile.name}>{profile.name || '未命名存储'}</strong><span>S3 兼容</span>{profile.in_use && <span className="m2-storage-profile-in-use">正在使用</span>}</div><p title={profile.endpoint}>{profile.endpoint || '未填写 Endpoint'}{profile.bucket ? ` · ${profile.bucket}` : ''}</p></div>
            <div className="m2-storage-profile-row-actions">
              <Button type="button" variant="secondary" size="sm" disabled={saving || testing} onClick={() => openEditProfile(profile)}><Pencil size={14} />编辑</Button>
              <Button type="button" variant="secondary" size="sm" title="测试此存储配置的对象写入、读取和删除权限" disabled={saving || testing} onClick={() => void testProfile(profile)}><Cable size={14} />{testing ? '测试中…' : '测试'}</Button>
              <Button type="button" variant="quiet" size="icon" aria-label={`移除 ${profile.name || '存储配置'}`} title={profile.in_use ? '已有媒体引用，不能移除' : '移除配置'} disabled={saving || testing || profile.in_use} onClick={() => setRemoveProfile(profile)}><Trash2 size={15} /></Button>
            </div>
          </article>})}</div> : <div className="m2-storage-profile-empty"><Database size={17} /><span>尚未添加云存储。添加成功后，这里会显示已保存的配置。</span></div>}
        </div>
      </Card> : <Card className="m2-settings-card m2-settings-retry-card">
        <div className="m2-settings-card-head"><span className="m2-settings-icon"><RotateCcw size={17} /></span><div><h2>重试与冷却</h2><p>分别配置失败重试条件和渠道冷却条件。</p></div></div>
        <div className="m2-settings-card-body">
          <section className="m2-settings-policy" aria-label="重试策略">
            <div className="m2-settings-policy-heading"><div><h3>失败重试</h3><p>只重试已确认未被上游受理的请求。</p></div><Switch checked={settings.retry_enabled} label="启用失败重试" onChange={value => set('retry_enabled', value)} /></div>
            <div className="m2-settings-fields">
              <Field label="允许重试的上游 HTTP 状态码" hint="逗号分隔状态码或范围；只在上游返回状态码且适配器确认可安全重试时生效。">
                <TextInput aria-label="允许重试的上游 HTTP 状态码" value={settings.retry_status_codes} aria-invalid={!validStatusExpression(settings.retry_status_codes)} disabled={!settings.retry_enabled} onChange={event => set('retry_status_codes', event.target.value)} />
              </Field>
              <Field label="额外重试次数" hint="首次提交之外最多再提交的次数，范围 0–100。">
                <TextInput aria-label="额外重试次数" type="number" min={0} max={100} step={1} value={settings.retry_max_retries} disabled={!settings.retry_enabled} onChange={event => set('retry_max_retries', Number(event.target.value))} />
              </Field>
              <Field label="重试渠道顺序" hint="优先级和权重仍决定候选渠道的实际分配。">
                <Select aria-label="重试渠道顺序" value={settings.retry_route_preference} disabled={!settings.retry_enabled} onValueChange={value => set('retry_route_preference', value as Settings['retry_route_preference'])} options={[
                  { value: 'ORIGINAL_CHANNEL_FIRST', label: '原渠道优先' },
                  { value: 'OTHER_CHANNELS_FIRST', label: '其它渠道优先' },
                  { value: 'PRIORITY_WEIGHT', label: '按优先级和权重' },
                ]} />
              </Field>
            </div>
          </section>
          <section className="m2-settings-policy" aria-label="冷却策略">
            <div className="m2-settings-policy-heading"><div><h3>失败冷却</h3><p>命中状态码后，暂时跳过对应渠道或凭证。</p></div><Switch checked={settings.cooldown_enabled} label="启用失败冷却" onChange={value => set('cooldown_enabled', value)} /></div>
            <div className="m2-settings-fields">
              <Field label="触发冷却的上游 HTTP 状态码" hint="只对命中这些状态码的上游失败执行冷却。">
                <TextInput aria-label="触发冷却的上游 HTTP 状态码" value={settings.cooldown_status_codes} aria-invalid={!validStatusExpression(settings.cooldown_status_codes)} disabled={!settings.cooldown_enabled} onChange={event => set('cooldown_status_codes', event.target.value)} />
              </Field>
              <Field label="冷却时间（秒）" hint="0 使用自动退避；上游 Retry-After 可以延长冷却时间。">
                <TextInput aria-label="冷却时间（秒）" type="number" min={0} max={86400} step={1} value={settings.cooldown_seconds} disabled={!settings.cooldown_enabled} onChange={event => set('cooldown_seconds', Number(event.target.value))} />
              </Field>
            </div>
          </section>
          <div className="m2-settings-note"><ShieldAlert size={15} /><span>HTTP 状态码是重试/冷却的配置条件；已受理或结果不明的请求仍会先查询核对，不会直接重发。</span></div>
        </div>
      </Card>}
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
