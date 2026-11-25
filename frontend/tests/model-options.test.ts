import { describe, expect, it } from 'vitest'
import { channelModelInventory, eligibleModelChannels } from '../src/features/models/model-options'
import type { ModelRouting } from '../src/shared/domain/models'
import type { Channel } from '../src/shared/domain/channels'

function channel(id: string): Channel {
  return { id, tenant_id: 'tenant', name: id, protocol: 'OPENAI', adapter_revision: 'images', status: 'ACTIVE', config_version: '1', priority: 0, weight: 1, max_remote_operations: 0, created_at: '2026-10-09', updated_at: '2026-10-09' }
}
function model(name: string, channelID: string, upstream: string): ModelRouting {
  return {
    model: { id: name, tenant_id: 'tenant', public_id: name, status: 'ACTIVE', created_at: '2026-10-09', updated_at: '2026-10-09' },
    routes: [{ channel_id: channelID, upstream_model_id: upstream, tenant_id: 'tenant', model_revision_id: 'revision', adapter_revision: 'images', priority: 0, weight: 1, status: 'ACTIVE', current_concurrency: 4, created_at: '2026-10-09' }],
  }
}

describe('Configured channel model inventory', () => {
  it('deduplicates actual models while retaining aliases, live occupancy and disabled mappings', () => {
    const first = model('gpt-6-1', 'a', 'gpt-6'), second = model('gpt-6-2', 'a', 'gpt-6')
    second.model.status = 'DISABLED'
    second.routes[0].status = 'DISABLED'
    const inventory = channelModelInventory([first, second, model('gpt-6-1', 'b', 'gpt-6')])
    expect(inventory.get('a')).toEqual([{ name: 'gpt-6', aliases: ['gpt-6-1', 'gpt-6-2'], current: 4, template: '' }])
    expect(inventory.get('b')).toHaveLength(1)
  })

  it('excludes a channel with no corresponding model even when it has other models', () => {
    const first = model('gpt-6-1', 'a', 'gpt-6')
    const inventory = channelModelInventory([first, model('other-alias', 'b', 'unrelated'), model('gpt-6-2', 'c', 'gpt-6')])
    const channels = ['a', 'b', 'c', 'empty'].map(channel)
    expect(eligibleModelChannels(channels, inventory, first).map(item => item.id)).toEqual(['a', 'c'])
    expect(eligibleModelChannels(channels, inventory).map(item => item.id)).toEqual(['a', 'b', 'c'])
  })

  it('retains explicitly configured cross-provider mappings', () => {
    const first = model('studio', 'a', 'gpt-image'), other = model('studio', 'b', 'gemini-image')
    first.routes.push(other.routes[0])
    const inventory = channelModelInventory([first])
    expect(eligibleModelChannels(['a', 'b', 'empty'].map(channel), inventory, first).map(item => item.id)).toEqual(['a', 'b'])
  })
})
