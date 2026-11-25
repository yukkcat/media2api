import { parse, stringify } from 'lossless-json'

export function formatJSON(value: unknown): string {
  return stringify(value, null, 2) ?? ''
}

export function formatJSONText(value: string): string {
  try {
    return formatJSON(parse(value))
  } catch {
    return value
  }
}
