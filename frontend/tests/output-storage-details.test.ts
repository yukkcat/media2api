import { createElement, type ReactNode } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { OutputStorageDetails } from '../src/shared/components/output-storage-details'
import { TestRunResult } from '../src/features/playground/run-result'
import type { Artifact } from '../src/features/playground/protocols'
import type { OutputStorage, UsageArtifact } from '../src/shared/domain/usage'

// Popover placement/interaction is covered by the shared component's browser
// tests; expose its content here to verify every user-facing storage state.
vi.mock('../src/shared/components/hover-details', () => ({
  HoverDetails: ({ label, trigger, children }: { label: string; trigger: ReactNode; children: ReactNode }) => createElement('section', { 'aria-label': label }, trigger, children),
}))

const render = (storage?: OutputStorage) => renderToStaticMarkup(createElement(OutputStorageDetails, { storage }))

afterEach(() => vi.useRealTimers())

describe('shared output storage details', () => {
  it('preserves older records without inventing a storage state', () => {
    expect(render()).toBe('')
  })

  it('displays temporary results until expiry', () => {
    vi.useFakeTimers().setSystemTime(new Date('2026-11-14T00:00:00Z'))
    const temporary = render({ expires_at: '2026-11-15T00:00:00Z' })
    expect(temporary).toContain('限时保存')
    expect(temporary).toContain('结果到期')
    expect(temporary).toContain('到期后将清理')
    expect(render({ expires_at: '2026-11-13T00:00:00Z' })).toContain('临时结果已到期')
  })

})

describe('test result storage identity', () => {
  const outputArtifacts: UsageArtifact[] = [
    { id: 'art_second', content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', created_at: '2026-11-14T00:00:00Z', storage: { expires_at: '2020-11-15T00:00:00Z' } },
    { id: 'art_first', content_status: 'AVAILABLE', retention_status: 'RETAINED', media_type: 'image/png', created_at: '2026-11-14T00:00:00Z', storage: { expires_at: '2099-11-15T00:00:00Z' } },
  ]
  function resultMarkup(artifacts: Artifact[]) {
    return renderToStaticMarkup(createElement(TestRunResult, {
      run: { status: '已完成', artifacts } as Parameters<typeof TestRunResult>[0]['run'], protocolLabel: 'OpenAI',
      onCopy: async () => {}, onClear: () => {}, onRefresh: () => {}, canRefresh: false, outputArtifacts,
    }))
  }

  it('matches each result by artifact ID even when the metadata order differs', () => {
    const markup = resultMarkup([{ id: 'art_first' }, { id: 'art_second' }])
    const cards = [...markup.matchAll(/<article class="m2-test-artifact">([\s\S]*?)<\/article>/g)].map(match => match[1])
    expect(cards).toHaveLength(2)
    expect(cards[0]).toContain('限时保存')
    expect(cards[0]).not.toContain('临时结果已到期')
    expect(cards[1]).toContain('临时结果已到期')
  })

  it('does not assign storage evidence to a native result without an ID or with an unknown ID', () => {
    expect(resultMarkup([{}, { id: 'art_unknown' }])).not.toContain('结果保存详情')
  })
})
