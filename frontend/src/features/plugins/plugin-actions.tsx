import { Link } from 'react-router-dom'
import { ArrowUpRight } from 'lucide-react'
import type { PluginDescriptor } from '@/shared/api/types'
import { availableProviderPlugins } from '@/shared/domain/plugins'
import { pluginDisplayName } from '@/shared/domain/protocol-display'

export function canConfigurePlugin(entry: PluginDescriptor): boolean {
  return availableProviderPlugins([entry]).length > 0
}

export function ConfigurePluginLink({ entry }: { entry: PluginDescriptor }) {
  if (!canConfigurePlugin(entry)) return null
  const params = new URLSearchParams({ new: '1', plugin: entry.manifest.key.id, version: entry.manifest.key.version })
  return <Link to={`/channels?${params}`} className="m2-button m2-button-secondary m2-button-sm m2-plugin-configure-link" aria-label={`配置 ${pluginDisplayName(entry)} 渠道`}>配置渠道<ArrowUpRight size={14} /></Link>
}
