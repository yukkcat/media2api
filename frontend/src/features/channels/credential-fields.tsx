import { useId } from 'react'
import { TextInput } from '@/shared/ui'
import type { CredentialDraft } from './credential-material'

export function CredentialFields({ value, onChange, profile, error, optional = false, configured = false, hint }: { value: CredentialDraft; onChange: (next: CredentialDraft) => void; profile: string; error?: string; optional?: boolean; configured?: boolean; hint?: string }) {
  const errorID = useId()
  const update = (field: keyof CredentialDraft, next: string) => onChange({ ...value, [field]: next })
  const signed = profile === 'jimeng-images' || profile === 'hunyuan-images'
  const token = profile === 'imagen-images' || profile === 'firefly-images'
  const paired = signed || profile === 'firefly-images'
  const keyLabel = token ? 'Access Token' : '上游 Key'
  const help = hint ?? (configured ? paired ? '留空保持不变；更换时填写完整认证信息。' : '留空保持不变，填写新 Key 后替换。' : undefined)
  function secretField(field: 'apiKey' | 'accessKey' | 'secretKey' | 'sessionToken' | 'clientID', label: string, optionalField = false) {
    return <div className="m2-field"><label className="m2-field-label" htmlFor={`${errorID}-${field}`}>{label}{!optionalField && !optional && <em>*</em>}</label><TextInput id={`${errorID}-${field}`} type="password" aria-label={label} value={value[field]} placeholder={optionalField ? '选填' : configured ? '已配置，留空保持不变' : `填写${label}`} autoComplete="new-password" spellCheck={false} onChange={event => update(field, event.target.value)} aria-invalid={!!error} aria-describedby={[help ? `${errorID}-hint` : '', error ? errorID : ''].filter(Boolean).join(' ') || undefined} /></div>
  }
  return <div className="m2-credential-fields">
    <div className={`m2-credential-secret-fields${paired ? ' is-paired' : ''}`}>
      {signed ? <>{secretField('accessKey', profile === 'jimeng-images' ? 'Access Key ID' : 'SecretId')}{secretField('secretKey', profile === 'jimeng-images' ? 'Secret Access Key' : 'SecretKey')}</> : secretField('apiKey', keyLabel)}
      {profile === 'firefly-images' && secretField('clientID', 'Adobe Client ID')}
      {signed && secretField('sessionToken', 'Session Token（可选）', true)}
    </div>
    {help && <small id={`${errorID}-hint`}>{help}</small>}
    {error && <small id={errorID} className="m2-field-error" role="alert">{error}</small>}
  </div>
}
