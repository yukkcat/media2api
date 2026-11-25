import { Field, Select, Switch, TextInput } from '@/shared/ui'
import type { StoragePreset, StorageProfile, StorageProfileSecrets } from './storage-types'

const presetOptions = [
  { value: 'R2', label: 'Cloudflare R2' },
  { value: 'COS', label: '腾讯云 COS' },
  { value: 'OSS', label: '阿里云 OSS' },
  { value: 'MINIO', label: 'MinIO' },
  { value: 'CUSTOM', label: '自定义 S3' },
]

const endpointExamples: Record<StoragePreset, string> = {
  R2: 'https://<账户 ID>.r2.cloudflarestorage.com',
  COS: 'https://cos.<地域>.myqcloud.com',
  OSS: 'https://oss-<地域>.aliyuncs.com',
  MINIO: 'http://<MinIO 主机>:9000',
  CUSTOM: 'https://s3.example.com',
}

type Props = {
  profile: StorageProfile
  secrets: StorageProfileSecrets
  preset: StoragePreset
  disabled?: boolean
  onChange: (patch: Partial<StorageProfile>) => void
  onSecretsChange: (secrets: StorageProfileSecrets) => void
  onPresetChange: (preset: StoragePreset) => void
}

export function StorageProfileEditor({ profile, secrets, preset, disabled = false, onChange, onSecretsChange, onPresetChange }: Props) {
  const identityLocked = disabled || profile.in_use
  const endpointHint = `请填写服务端可访问的 S3 API 地址，例如 ${endpointExamples[preset]}。`

  return <div className="m2-settings-fields m2-storage-profile-fields">
    <Field label="参数预设"><Select aria-label="参数预设" value={preset} disabled={identityLocked} onValueChange={value => onPresetChange(value as StoragePreset)} options={presetOptions} /></Field>
    <Field label="配置名称" required><TextInput aria-label="配置名称" value={profile.name} disabled={disabled} onChange={event => onChange({ name: event.target.value })} placeholder="例如：生产媒体存储" /></Field>
    <Field label="S3 Endpoint" required hint={endpointHint}><TextInput aria-label="S3 Endpoint" value={profile.endpoint} disabled={identityLocked} onChange={event => onChange({ endpoint: event.target.value })} placeholder={endpointExamples[preset]} /></Field>
    <Field label="Bucket" required><TextInput aria-label="Bucket" value={profile.bucket} disabled={identityLocked} onChange={event => onChange({ bucket: event.target.value })} placeholder="media2api" /></Field>
    <Field label="Region" hint="R2 通常填写 auto；其他服务按其控制台中的地域填写。"><TextInput aria-label="Region" value={profile.region} disabled={identityLocked} onChange={event => onChange({ region: event.target.value })} placeholder={preset === 'R2' ? 'auto' : '例如：ap-guangzhou'} /></Field>
    <Field label="对外 S3 端点" hint="可选，留空使用 S3 Endpoint 生成下载链接。此处需填写 S3 API 地址，不能填写 CDN 或 R2 公共桶地址。"><TextInput aria-label="对外 S3 端点" value={profile.public_endpoint} disabled={disabled} onChange={event => onChange({ public_endpoint: event.target.value })} placeholder={endpointExamples[preset]} /></Field>
    <Field label="Access Key"><TextInput aria-label="Access Key" type="password" autoComplete="off" value={secrets.access_key} disabled={disabled} onChange={event => onSecretsChange({ ...secrets, access_key: event.target.value })} placeholder={profile.access_key_configured ? '已配置，留空保持不变' : '输入 Access Key'} /></Field>
    <Field label="Secret Key"><TextInput aria-label="Secret Key" type="password" autoComplete="off" value={secrets.secret_key} disabled={disabled} onChange={event => onSecretsChange({ ...secrets, secret_key: event.target.value })} placeholder={profile.secret_key_configured ? '已配置，留空保持不变' : '输入 Secret Key'} /></Field>
    <div className="m2-storage-profile-options m2-storage-profile-options-wide">
      <label>HTTPS <Switch checked={profile.secure} label={`${profile.name || '存储'}使用 HTTPS`} disabled={identityLocked} onChange={value => onChange({ secure: value })} /></label>
      <label>Path style <Switch checked={profile.path_style} label={`${profile.name || '存储'}使用 Path style`} disabled={identityLocked} onChange={value => onChange({ path_style: value })} /></label>
    </div>
    {profile.in_use && <p className="m2-storage-profile-lock-note">已有任务记录引用此配置。为保持历史结果可读，服务商、Endpoint、Bucket 和寻址方式已锁定；凭据仍可轮换。</p>}
  </div>
}
