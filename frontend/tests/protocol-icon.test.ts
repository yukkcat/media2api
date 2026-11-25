import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import fixture from './fixtures/plugin-documentation.json'
import { readPluginPage } from '../src/shared/api/operator-catalog'
import { PluginIcon } from '../src/shared/components/plugin-icon'
import { ProtocolIcon } from '../src/shared/components/protocol-icon'
import { ProtocolOptionIcon } from '../src/shared/components/protocol-option-icon'
import { ChannelPluginMark } from '../src/features/channels/channel-table'
import type { Channel } from '../src/shared/domain/channels'
import { imageProtocolLabels } from '../src/shared/image-protocols'

const markup = (protocol: string) => renderToStaticMarkup(createElement(ProtocolIcon, { protocol }))

describe('shared protocol identity', () => {
  it.each(Object.keys(imageProtocolLabels))('%s retains a brand without catalog data', protocol => {
    const output = markup(protocol)
    expect(output).toContain('data-provider=')
    expect(output).toContain('<svg')
    expect(output).not.toContain('m2-protocol m2-protocol-')
  })

  it.each(['CUSTOM', 'CUSTOM_CLIENT', 'OpenAI compatible proxy', 'UNKNOWN'])('%s has a neutral fallback', protocol => {
    const output = markup(protocol)
    expect(output).toContain('<svg')
    expect(output).not.toContain('data-provider=')
  })

  it('uses the same identity in protocol selectors and preserves custom plugin identity', () => {
    const plugin = readPluginPage({ data: [fixture['provider/stability-images']], scope: 'operator_process', snapshot_id: 'test' }).data[0]
    const registered = renderToStaticMarkup(createElement(ProtocolIcon, { protocol: 'CUSTOM', plugin }))
    expect(registered).toContain('data-provider="stability"')
    const extension = { ...plugin, origin: 'custom' as const }
    const output = renderToStaticMarkup(createElement(ProtocolOptionIcon, { option: { id: 'OPENAI', plugin: extension } }))
    expect(output).toContain('<svg')
    expect(output).not.toContain('data-provider=')
  })

  it('keeps a trusted brand when a package version differs from its installed executor version', () => {
    const plugin = readPluginPage({ data: [fixture['provider/stability-images']], scope: 'operator_process', snapshot_id: 'test' }).data[0]
    plugin.execution_key = { ...plugin.manifest.key }
    plugin.package_id = 'stability-images'
    plugin.manifest.key.version = '1.2.0'
    expect(renderToStaticMarkup(createElement(PluginIcon, { entry: plugin }))).toContain('data-provider="stability"')
    plugin.execution_key.version = 'unavailable'
    expect(renderToStaticMarkup(createElement(PluginIcon, { entry: plugin }))).not.toContain('data-provider=')
  })

  it.each(['CUSTOM', 'OPENAI', 'GEMINI'])('channels retain their mark without an exact %s plugin binding', protocol => {
    const channel = { protocol, adapter_revision: 'unavailable/version' } as Channel
    const output = renderToStaticMarkup(createElement(ChannelPluginMark, { channel, plugins: [] }))
    expect(output).toContain('m2-channel-plugin-mark')
    expect(output).toContain('<svg')
    if (protocol === 'CUSTOM') expect(output).not.toContain('data-provider=')
  })
})
