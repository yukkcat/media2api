import { describe, expect, it } from 'vitest'
import { compareReleaseVersions, parseReleaseNotes, splitInlineCode } from '@/features/system-update/release'

describe('system update release notes', () => {
  it('parses unreleased and dated entries with typed bullets', () => {
    const entries = parseReleaseNotes('# 更新日志\n\n## v1.2.0 - 2026-11-16\n\n- [修复] 修复 `CHANGELOG.md` 显示。\n- [优化] 优化版本弹窗。\n\n## 未发布\n\n- [测试] 远端日志。')
    expect(entries).toEqual([
      { version: 'v1.2.0', date: '2026-11-16', items: [{ type: '修复', content: '修复 `CHANGELOG.md` 显示。' }, { type: '优化', content: '优化版本弹窗。' }] },
      { version: '未发布', date: '', items: [{ type: '测试', content: '远端日志。' }] },
    ])
  })

  it('keeps inline code separate from normal text', () => {
    expect(splitInlineCode('读取 `CHANGELOG.md` 后显示')).toEqual([
      { kind: 'text', content: '读取 ' },
      { kind: 'code', content: 'CHANGELOG.md' },
      { kind: 'text', content: ' 后显示' },
    ])
  })

  it('compares semantic release and prerelease versions accurately', () => {
    expect(compareReleaseVersions('v0.1.0-rc.8', 'v0.1.0-rc.7')).toBe(1)
    expect(compareReleaseVersions('0.1.0-rc.7', 'v0.1.0-rc.7')).toBe(0)
    expect(compareReleaseVersions('v0.1.0-rc.10', 'v0.1.0-rc.2')).toBe(1)
    expect(compareReleaseVersions('v0.1.0', 'v0.1.0-rc.8')).toBe(1)
    expect(compareReleaseVersions('未发布', 'v0.1.0-rc.8')).toBeNull()
  })
})
