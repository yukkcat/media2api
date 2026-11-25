import { describe, expect, it, vi } from 'vitest'
import { readCursorPageTarget, type CursorPageFetchResult } from '../src/shared/cursor-pagination'

function pageResult(count: number, hasNextPage: boolean): CursorPageFetchResult {
  return { data: { pages: Array.from({ length: count }, () => ({})) }, hasNextPage, isFetchNextPageError: false }
}

describe('readCursorPageTarget', () => {
  it('reads through the requested page and stops at the final page when the cursor ends', async () => {
    const fetchNextPage = vi.fn()
      .mockResolvedValueOnce(pageResult(2, true))
      .mockResolvedValueOnce(pageResult(3, false))

    await expect(readCursorPageTarget({ requestedPage: 5, loadedPages: 1, hasMore: true, fetchNextPage, isCurrent: () => true })).resolves.toMatchObject({
      targetPage: 3,
      loadedPages: 3,
      hasMore: false,
      pagesRead: 2,
      cancelled: false,
      statusMessage: '共 3 页，已到最后一页。',
    })
  })

  it('caps one jump at 20 fetched pages', async () => {
    let count = 1
    const fetchNextPage = vi.fn(async () => pageResult(++count, true))

    await expect(readCursorPageTarget({ requestedPage: 50, loadedPages: 1, hasMore: true, fetchNextPage, isCurrent: () => true })).resolves.toMatchObject({
      targetPage: 21,
      pagesRead: 20,
      cancelled: false,
      statusMessage: '本次已读取 20 页，可继续跳转。',
    })
    expect(fetchNextPage).toHaveBeenCalledTimes(20)
  })

  it('stops after an error or a cursor that does not add pages', async () => {
    const failed = vi.fn(async () => ({ data: { pages: [{}] }, hasNextPage: true, isFetchNextPageError: true }))
    await expect(readCursorPageTarget({ requestedPage: 3, loadedPages: 1, hasMore: true, fetchNextPage: failed, isCurrent: () => true })).resolves.toMatchObject({
      targetPage: 1,
      loadedPages: 1,
      cancelled: false,
      statusMessage: '读取失败，已停在最后读取的页。',
    })

    const stalled = vi.fn(async () => pageResult(1, true))
    await expect(readCursorPageTarget({ requestedPage: 3, loadedPages: 1, hasMore: true, fetchNextPage: stalled, isCurrent: () => true })).resolves.toMatchObject({
      targetPage: 1,
      loadedPages: 1,
      pagesRead: 0,
      statusMessage: '读取失败，已停在最后读取的页。',
    })
  })

  it('marks a jump cancelled when the owning filter or page size changed', async () => {
    const fetchNextPage = vi.fn(async () => pageResult(2, true))

    await expect(readCursorPageTarget({ requestedPage: 4, loadedPages: 1, hasMore: true, fetchNextPage, isCurrent: () => false })).resolves.toMatchObject({
      targetPage: 1,
      loadedPages: 1,
      cancelled: true,
      statusMessage: '',
    })
  })
})
