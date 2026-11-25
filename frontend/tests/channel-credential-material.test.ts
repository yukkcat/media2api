import { describe, expect, it } from 'vitest'
import { canReuseCredential, credentialProfile, emptyCredential, encodeCredential, hasCredential } from '../src/features/channels/credential-material'
import { channelPlugin, channelPluginName, pluginBaseURL, type Channel } from '../src/shared/domain/channels'
import type { ProviderPlugin } from '../src/shared/domain/plugins'

const provider = (id: string): ProviderPlugin => ({ manifest: { key: { id, version: '1.0.0', kind: 'provider' }, name: id, api_version: 'v1', schema_version: 'v1', lifecycle: 'published', capabilities: ['image.generate'], protocol_family: { id: `media2api/${id}`, name: '即梦 API', author: 'Media2API', category: 'official' } }, origin: 'trusted', routes: [], provider_binding: { protocol: 'CUSTOM', adapter_revision: `plugin/${id}/1.0.0` } })

describe('channel identity and credential encoding', () => {
  it('resolves official plugins by exact binding instead of CUSTOM storage protocol', () => {
    const plugin = provider('jimeng-images')
    const channel = { protocol: 'CUSTOM', adapter_revision: 'plugin/jimeng-images/1.0.0' } as Channel
    expect(channelPluginName(channel, [plugin])).toBe('即梦 API')
    expect(channelPlugin(channel, [provider('seedream-images')])).toBeUndefined()
    expect(channelPluginName(channel, [])).toBe('自定义协议')
    expect(channelPlugin({ protocol: 'CUSTOM' } as Channel, [plugin])).toBeUndefined()
    expect(credentialProfile(plugin)).toBe('jimeng-images')
    expect(credentialProfile({ ...plugin, origin: 'builtin' })).toBe('api-key')
  })
  it.each(['jimeng-images', 'hunyuan-images', 'firefly-images', 'imagen-images'])('keeps %s authentication tied to its executor when the cloud package version changes', id => {
    const installed = provider(id)
    const packaged: ProviderPlugin = { ...installed, package_id: id, execution_key: installed.manifest.key, manifest: { ...installed.manifest, key: { ...installed.manifest.key, version: '2.0.0' } } }
    expect(credentialProfile(packaged)).toBe(id)
    expect(canReuseCredential(installed, packaged)).toBe(true)
    expect(credentialProfile({ ...packaged, execution_key: { ...installed.manifest.key, version: 'missing-executor' } })).toBe('api-key')
  })
  it('encodes ordinary tokens unchanged and detects blank authentication fields', () => {
    expect(encodeCredential({ ...emptyCredential(), apiKey: 'test-token' }, 'api-key')).toBe('test-token')
    expect(hasCredential(emptyCredential())).toBe(false)
    expect(hasCredential({ ...emptyCredential(), apiKey: '  ' })).toBe(false)
    expect(hasCredential({ ...emptyCredential(), apiKey: 'test-token' })).toBe(true)
    expect(() => encodeCredential(emptyCredential(), 'api-key')).toThrow('上游 Key')
  })
  it('retains credentials for known plugins with matching profiles across protocol bindings', () => {
    const openai = { ...provider('openai'), origin: 'builtin' as const, provider_binding: { protocol: 'OPENAI', adapter_revision: 'openai/images/v1' } }
    const gemini = { ...provider('gemini'), origin: 'builtin' as const, provider_binding: { protocol: 'GEMINI', adapter_revision: 'gemini/images/v1' } }
    expect(canReuseCredential(openai, gemini)).toBe(true)
    expect(canReuseCredential(gemini, openai)).toBe(true)
    expect(canReuseCredential(provider('jimeng-images'), provider('jimeng-images'))).toBe(true)
    expect(canReuseCredential(provider('firefly-images'), provider('firefly-images'))).toBe(true)
  })
  it('does not infer compatibility for an unresolved plugin from the default API key profile', () => {
    expect(canReuseCredential(undefined, provider('openai'))).toBe(false)
    expect(canReuseCredential(provider('openai'), undefined)).toBe(false)
    expect(canReuseCredential(undefined, undefined)).toBe(false)
  })
  it.each(['jimeng-images', 'hunyuan-images', 'firefly-images', 'imagen-images'])('requires new authentication when changing between API key and %s', id => {
    expect(canReuseCredential(provider('studio-images'), provider(id))).toBe(false)
    expect(canReuseCredential(provider(id), provider('studio-images'))).toBe(false)
  })
  it('does not reuse structured material between different provider profiles', () => {
    expect(canReuseCredential(provider('jimeng-images'), provider('hunyuan-images'))).toBe(false)
    expect(canReuseCredential(provider('firefly-images'), provider('imagen-images'))).toBe(false)
  })
  it.each(['jimeng-images', 'hunyuan-images'])('encodes %s signing material for the existing resolver', profile => {
    const draft = { ...emptyCredential(), accessKey: 'access', secretKey: 'secret', sessionToken: 'session' }
    expect(JSON.parse(encodeCredential(draft, profile))).toEqual({ access_key_id: 'access', secret_access_key: 'secret', session_token: 'session' })
    expect(() => encodeCredential({ ...draft, secretKey: '' }, profile)).toThrow()
  })
  it('keeps Firefly OAuth token and client ID in their distinct fields', () => {
    expect(JSON.parse(encodeCredential({ ...emptyCredential(), apiKey: 'oauth-token', clientID: 'client' }, 'firefly-images'))).toEqual({ api_key: 'oauth-token', headers: { 'x-api-key': 'client' } })
    expect(() => encodeCredential({ ...emptyCredential(), apiKey: 'oauth-token' }, 'firefly-images')).toThrow('Client ID')
    expect(() => encodeCredential({ ...emptyCredential(), apiKey: '{"api_key":"oauth-token"}', clientID: 'client' }, 'firefly-images')).toThrow('不支持 JSON 凭据')
  })
  it('encodes Vertex OAuth tokens without extra headers', () => {
    expect(encodeCredential({ ...emptyCredential(), apiKey: 'oauth-token' }, 'imagen-images')).toBe('oauth-token')
    expect(() => encodeCredential(emptyCredential(), 'imagen-images')).toThrow('Access Token')
  })
  it('rejects credential injection and overlarge material', () => {
    expect(() => encodeCredential({ ...emptyCredential(), apiKey: 'key\nother' }, 'api-key')).toThrow('换行')
    expect(() => encodeCredential({ ...emptyCredential(), apiKey: 'oauth-token', clientID: 'client\rother' }, 'firefly-images')).toThrow('换行')
    expect(() => encodeCredential({ ...emptyCredential(), accessKey: 'access', secretKey: 'secret', sessionToken: 'session\nother' }, 'jimeng-images')).toThrow('换行')
    expect(() => encodeCredential({ ...emptyCredential(), apiKey: 'a'.repeat(17000) }, 'api-key')).toThrow('16 KiB')
  })
  it('rejects pasted JSON instead of interpreting it as connection configuration', () => {
    const json = '{"api_key":"test","api_version":"v1beta","headers":{"X-Test":"x"}}'
    expect(() => encodeCredential({ ...emptyCredential(), apiKey: json }, 'api-key')).toThrow('不支持 JSON 凭据')
  })
  it('uses the plugin documented Base URL, preserving required workspace placeholders', () => {
    const plugin = provider('qwen-images')
    plugin.manifest.documentation = { schema_version: 'v1', audience: 'Qwen', summary: 'test', overview: [{ name: 'Base URL', value: 'https://{WorkspaceId}.example/v1；请替换工作空间' }], links: [], examples: [], models: [], operations: [] }
    expect(pluginBaseURL(plugin)).toBe('https://{WorkspaceId}.example/v1')
  })
})
