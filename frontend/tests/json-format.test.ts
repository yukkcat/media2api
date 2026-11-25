import { describe, expect, it } from 'vitest'
import { formatJSON, formatJSONText } from '../src/shared/domain/json-format'

describe('shared JSON formatting', () => {
  it('pretty-prints JSON text without losing large numeric precision', () => {
    expect(formatJSONText('{"id":9007199254740993,"nested":{"ok":true}}')).toBe('{\n  "id": 9007199254740993,\n  "nested": {\n    "ok": true\n  }\n}')
  })

  it('leaves invalid JSON text unchanged', () => {
    expect(formatJSONText('{broken json')).toBe('{broken json')
  })

  it('formats protocol preview values with the shared formatter', () => {
    expect(formatJSON({ ok: true })).toBe('{\n  "ok": true\n}')
  })
})
