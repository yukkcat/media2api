export type CursorPageFetchResult = {
  data?: { pages: unknown[] }
  hasNextPage: boolean
  isFetchNextPageError: boolean
}

export type CursorPageJumpResult = {
  targetPage: number
  loadedPages: number
  hasMore: boolean
  pagesRead: number
  cancelled: boolean
  statusMessage: string
}

export async function readCursorPageTarget({
  requestedPage,
  loadedPages: initialLoadedPages,
  hasMore: initialHasMore,
  fetchNextPage,
  isCurrent,
  maxPages = 20,
}: {
  requestedPage: number
  loadedPages: number
  hasMore: boolean
  fetchNextPage: () => Promise<CursorPageFetchResult>
  isCurrent: () => boolean
  maxPages?: number
}): Promise<CursorPageJumpResult> {
  let loadedPages = initialLoadedPages
  let hasMore = initialHasMore
  let pagesRead = 0
  let stoppedByError = false

  while (loadedPages < requestedPage && hasMore && pagesRead < maxPages) {
    const result = await fetchNextPage()
    if (!isCurrent()) {
      return { targetPage: Math.max(1, loadedPages), loadedPages, hasMore, pagesRead, cancelled: true, statusMessage: '' }
    }
    if (result.isFetchNextPageError) {
      stoppedByError = true
      break
    }

    const nextLoadedPages = result.data?.pages.length ?? loadedPages
    if (nextLoadedPages <= loadedPages) {
      stoppedByError = true
      break
    }

    loadedPages = nextLoadedPages
    hasMore = result.hasNextPage
    pagesRead += 1
  }

  const targetPage = Math.min(requestedPage, Math.max(loadedPages, 1))
  const statusMessage = targetPage === requestedPage
    ? ''
    : hasMore && pagesRead >= maxPages
      ? `本次已读取 ${maxPages} 页，可继续跳转。`
      : hasMore || stoppedByError
        ? '读取失败，已停在最后读取的页。'
        : `共 ${loadedPages} 页，已到最后一页。`

  return { targetPage, loadedPages, hasMore, pagesRead, cancelled: false, statusMessage }
}
