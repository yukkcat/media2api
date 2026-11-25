export type Rules = { mode: 'plugin' | 'custom'; success_codes: string; failure_codes: string }

export function validateResponseRules(rules: Rules): string {
  if (rules.mode === 'plugin') return ''
  function codes(value: string, min: number, max: number) {
    if (!value.trim() || value.length > 1024) throw new Error('请填写状态码，例如 200-299。')
    const result = new Set<number>()
    for (const item of value.split(',')) {
      const match = /^\s*(\d{3})\s*(?:-\s*(\d{3})\s*)?$/.exec(item)
      if (!match) throw new Error('状态码格式应为 200,201 或 200-299。')
      const first = Number(match[1]), last = Number(match[2] || match[1])
      if (first < min || last > max || first > last) throw new Error(`状态码须在 ${min}–${max} 之间。`)
      for (let code = first; code <= last; code++) result.add(code)
    }
    return result
  }
  try {
    const success = codes(rules.success_codes, 200, 299), failure = codes(rules.failure_codes, 400, 599)
    for (const code of success) if (failure.has(code)) return `状态码 ${code} 不能同时属于成功和失败。`
    return ''
  } catch (error) { return (error as Error).message }
}
