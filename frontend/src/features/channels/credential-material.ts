import type { ProviderPlugin } from '@/shared/domain/plugins'

export type CredentialDraft = {
  apiKey: string; accessKey: string; secretKey: string; sessionToken: string; clientID: string
}
export const emptyCredential = (): CredentialDraft => ({ apiKey: '', accessKey: '', secretKey: '', sessionToken: '', clientID: '' })

export function credentialProfile(plugin?: ProviderPlugin) {
  const execution = plugin?.execution_key ?? plugin?.manifest.key
  const id = execution?.id
  const shipped = plugin?.origin === 'trusted' && plugin.manifest.protocol_family?.id === `media2api/${id}` && plugin.provider_binding?.adapter_revision === `plugin/${id}/${execution?.version}`
  return shipped && ['jimeng-images', 'hunyuan-images', 'firefly-images', 'imagen-images'].includes(id ?? '') ? id! : 'api-key'
}

/** Compare authentication requirements, not storage protocols such as CUSTOM.
 * Missing catalogue entries cannot prove that a saved credential is compatible.
 * This does not verify that the upstream account accepts the existing key.
 */
export function canReuseCredential(from?: ProviderPlugin, to?: ProviderPlugin): boolean {
  return !!from && !!to && credentialProfile(from) === credentialProfile(to)
}

export function hasCredential(draft: CredentialDraft): boolean {
  return [draft.apiKey, draft.accessKey, draft.secretKey, draft.sessionToken, draft.clientID].some(value => !!value.trim())
}

const bytes = (value: string) => new TextEncoder().encode(value).length

/** Uses the encrypted credential contract consumed by ProviderResolver. */
export function encodeCredential(draft: CredentialDraft, profile: string): string {
  const material: Record<string, unknown> = {}
  if (profile === 'jimeng-images' || profile === 'hunyuan-images') {
    if (!draft.accessKey.trim() || !draft.secretKey.trim()) throw new Error(profile === 'jimeng-images' ? '请填写 Access Key ID 和 Secret Access Key' : '请填写 SecretId 和 SecretKey')
    material.access_key_id = draft.accessKey.trim(); material.secret_access_key = draft.secretKey.trim()
    if (draft.sessionToken.trim()) material.session_token = draft.sessionToken.trim()
  } else {
    if (draft.apiKey.trim().startsWith('{')) {
      throw new Error('请填写 Key 或 Token 本身，不支持 JSON 凭据。')
    }
    if (!draft.apiKey.trim()) throw new Error(profile === 'imagen-images' || profile === 'firefly-images' ? '请填写 Access Token' : '请填写上游 Key')
    material.api_key = draft.apiKey.trim()
    if (profile === 'firefly-images') {
      if (!draft.clientID.trim()) throw new Error('请填写 Adobe Client ID')
      material.headers = { 'x-api-key': draft.clientID.trim() }
    }
  }
  if ([draft.apiKey, draft.accessKey, draft.secretKey, draft.sessionToken, draft.clientID].some(value => /[\r\n]/.test(value))) throw new Error('凭据不能包含换行')
  const encoded = JSON.stringify(material)
  if (bytes(encoded) > 16384) throw new Error('凭据不能超过 16 KiB')
  return Object.keys(material).length === 1 && typeof material.api_key === 'string' ? material.api_key : encoded
}
