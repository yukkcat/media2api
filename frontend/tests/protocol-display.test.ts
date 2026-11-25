import { describe, expect, it } from 'vitest'
import type { PluginDescriptor } from '@/shared/api/types'
import { clientProtocolLabels } from '@/shared/image-protocols'
import { pluginDisplayName, protocolDisplayName } from '@/shared/domain/protocol-display'

describe('shared protocol display names', () => {
  it('uses friendly names for every built-in client protocol', () => {
    for (const [protocol, label] of Object.entries(clientProtocolLabels)) {
      expect(protocolDisplayName(protocol)).toBe(label)
      expect(protocolDisplayName(protocol)).not.toBe(protocol)
    }
  })

  it('uses generic labels for custom, test, and unknown protocol identifiers', () => {
    expect(protocolDisplayName('CUSTOM')).toBe('自定义协议')
    expect(protocolDisplayName('CUSTOM_CLIENT:some-revision')).toBe('自定义协议')
    expect(protocolDisplayName('FAKE')).toBe('Fake · 测试')
    expect(protocolDisplayName('ARTIFACT_INGRESS')).toBe('素材上传')
    expect(protocolDisplayName('FUTURE_PROTOCOL')).toBe('未知协议')
  })

  it('prefers a declared protocol family name without guessing from plugin IDs', () => {
    const plugin = {
      manifest: {
        name: 'Package title',
        protocol_family: { name: 'Declared protocol family' },
      },
    } as PluginDescriptor
    expect(pluginDisplayName(plugin)).toBe('Declared protocol family')
  })
})
