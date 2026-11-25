import type { PluginCatalogPage } from '@/shared/api/types'
import { OperatorError } from '@/shared/api/transport'

/** A partial or mixed snapshot must never become an authorization picker. */
export function inspectPluginPages(pages: PluginCatalogPage[], params: unknown[]) {
  const cursors = new Set<string>()
  const identities = new Set<string>()
  let invalid = pages.length > 128 || pages.length !== params.length
  for (const [index, page] of pages.entries()) {
    invalid ||= page.snapshot_id !== pages[0].snapshot_id || params[index] !== (index ? pages[index - 1].next_after : undefined)
    for (const plugin of page.data) {
      const { kind, id, version } = plugin.manifest.key
      const key = JSON.stringify([kind, id, version])
      invalid ||= identities.has(key)
      identities.add(key)
    }
    if (page.next_after) {
      invalid ||= cursors.has(page.next_after) || page.data.length === 0
      cursors.add(page.next_after)
    }
    invalid ||= index < pages.length - 1 && !page.next_after
  }
  invalid ||= identities.size > 16384 || (pages.length === 128 && !!pages.at(-1)?.next_after)
  return {
    error: invalid ? new OperatorError(200, 'invalid_response', '插件目录分页不一致，请重新读取。') : null,
    nextAfter: invalid ? undefined : pages.at(-1)?.next_after || undefined,
  }
}
