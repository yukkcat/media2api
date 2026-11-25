import { FlaskConical, ImageUp, Layers3, Puzzle } from 'lucide-react'
import type { PluginDescriptor } from '@/shared/api/types'
import { ProviderIcon } from './provider-icon'
import { pluginProtocolIdentity } from '@/shared/domain/protocol-identity'
import './plugin-icon.css'

/**
 * Render a protocol plugin's identity without importing feature-level plugin
 * cards into channel/model pages.  The icon is intentionally kept separate
 * from the plugin directory so it can be reused by any resource row.
 */
export function PluginIcon({ entry, size }: { entry: PluginDescriptor; size?: number }) {
  const style = size === undefined ? undefined : { width: size, height: size, flexBasis: size }
  const { id, kind } = entry.manifest.key
  // A custom extension's name is not evidence of a vendor or official endorsement.
  const builtin = entry.origin === 'builtin'
  if (builtin && (id === 'openai-images' || id === 'platform-images' || id === 'media2api-images' || id === 'gemini-images')) {
    return <span className="m2-plugin-icon" style={style}><ProviderIcon name={id === 'gemini-images' ? 'Gemini' : 'OpenAI'} size={size ?? 28} brand /></span>
  }
  const brand = ['openai-images', 'gemini-images', 'media2api-images'].includes(id) ? undefined : pluginProtocolIdentity(id)?.brand
  if (brand && entry.origin === 'trusted'
    && entry.manifest.protocol_family?.id === `media2api/${id}`
    && ((kind === 'provider' && entry.provider_binding?.protocol === 'CUSTOM'
      && entry.provider_binding.adapter_revision === `plugin/${id}/${entry.execution_key?.version ?? entry.manifest.key.version}`)
      || (kind === 'client' && entry.routes.includes(id === 'firefly-images' ? '/protocols/firefly/' : `/protocols/${id.replace('-images', '')}/v1/`)))) {
    return <span className="m2-plugin-icon" style={style}><ProviderIcon name={brand} size={size ?? 28} brand /></span>
  }
  const Icon = !builtin ? Puzzle
    : kind === 'client' && id === 'artifact-ingress' ? ImageUp
    : (kind === 'client' || kind === 'provider') && id === 'unified-async' ? Layers3
    : kind === 'provider' && id === 'fake-images' ? FlaskConical
    : Puzzle
  return <span className="m2-plugin-icon" style={style} aria-hidden="true"><Icon size={size ?? 25} strokeWidth={1.6} /></span>
}
