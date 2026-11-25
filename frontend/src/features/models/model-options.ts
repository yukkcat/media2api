import type { Channel } from '@/shared/domain/channels'
import type { ModelRouting } from '@/shared/domain/models'

export type ConfiguredUpstream = {
  name: string
  aliases: string[]
  current?: number
  template: string
}

/** Inventory comes from saved channel mappings, including disabled mappings. */
export function channelModelInventory(entries: ModelRouting[]): Map<string, ConfiguredUpstream[]> {
  const channels = new Map<string, ConfiguredUpstream[]>()
  for (const entry of entries) for (const route of entry.routes) {
    const models = channels.get(route.channel_id) ?? []
    const existing = models.find(model => model.name === route.upstream_model_id)
    if (existing) {
      if (!existing.aliases.includes(entry.model.public_id)) existing.aliases.push(entry.model.public_id)
      if (route.current_concurrency !== undefined) existing.current = route.current_concurrency
    } else {
      models.push({ name: route.upstream_model_id, aliases: [entry.model.public_id],
        current: route.current_concurrency, template: route.template_revision ?? '' })
    }
    channels.set(route.channel_id, models)
  }
  return channels
}

export function eligibleModelChannels(channels: Channel[], inventory: Map<string, ConfiguredUpstream[]>, entry?: ModelRouting): Channel[] {
  const targets = new Set(entry?.routes.map(route => route.upstream_model_id) ?? [])
  if (entry) targets.add(entry.model.public_id)
  return channels.filter(channel => {
    const models = inventory.get(channel.id) ?? []
    if (!models.length) return false
    if (!entry?.routes.length || entry.routes.some(route => route.channel_id === channel.id)) return true
    return models.some(model => targets.has(model.name) || model.aliases.includes(entry.model.public_id))
  })
}
