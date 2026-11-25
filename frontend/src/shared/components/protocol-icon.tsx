import { FlaskConical, ImageUp, Layers3, Puzzle } from 'lucide-react'
import type { PluginDescriptor } from '@/shared/api/types'
import { imageProtocolIdentities } from '@/shared/domain/protocol-identity'
import { pluginDisplayName, protocolDisplayName } from '@/shared/domain/protocol-display'
import type { ImageProtocol } from '@/shared/image-protocols'
import { PluginIcon } from './plugin-icon'
import { ProviderIcon } from './provider-icon'
import './protocol-icon.css'

/** Known wire formats have stable marks even when a plugin catalog is unavailable. */
export function ProtocolIcon({ protocol, plugin, size = 20 }: { protocol: string; plugin?: PluginDescriptor; size?: number }) {
  const normalized = protocol.trim().toUpperCase()
  const identity = imageProtocolIdentities[normalized as ImageProtocol]
  const Fallback = normalized === 'UNIFIED_ASYNC' || normalized === 'ASYNC' ? Layers3
    : normalized === 'FAKE' ? FlaskConical
    : normalized === 'ARTIFACT_INGRESS' ? ImageUp
    : Puzzle
  return <span className="m2-protocol-icon" data-protocol={normalized} role="img" aria-label={plugin ? pluginDisplayName(plugin) : protocolDisplayName(protocol)} style={{ width: size, height: size }}>
    {plugin ? <PluginIcon entry={plugin} size={size} /> : identity ? <ProviderIcon name={identity.brand} size={size} brand /> : <Fallback size={size} strokeWidth={1.6} aria-hidden="true" />}
  </span>
}
