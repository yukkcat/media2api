import { useEffect, useRef, useState, type FormEvent } from 'react'
import { readCursorPageTarget, type CursorPageFetchResult } from './cursor-pagination'

type ResourcePaginationOptions = {
  pageSize: number
  onPageSizeChange: (size: number) => void
  loadedPages: number
  hasMore?: boolean
  totalPages?: number
  loading?: boolean
  fetchNextPage?: () => Promise<CursorPageFetchResult>
  resetKey?: string
}

/** Shared page navigation for complete collections and incrementally read cursor pages. */
export function useResourcePagination({ pageSize, onPageSizeChange, loadedPages, hasMore = false, totalPages, loading = false, fetchNextPage, resetKey = '' }: ResourcePaginationOptions) {
  const [page, setPage] = useState(0)
  const [input, setInput] = useState<string | null>(null)
  const [status, setStatus] = useState('')
  const [jumping, setJumping] = useState(false)
  const sequence = useRef({ value: 0 }).current
  const pageIndex = Math.min(page, Math.max(loadedPages - 1, 0))
  const knownTotalPages = totalPages ?? (!hasMore ? Math.max(loadedPages, 1) : undefined)

  useEffect(() => {
    sequence.value++
    setPage(0)
    setInput(null)
    setStatus('')
    setJumping(false)
    return () => { sequence.value++ }
  }, [pageSize, resetKey, sequence])

  async function navigate(requestedPage: number) {
    if (loading || jumping || !Number.isSafeInteger(requestedPage) || requestedPage < 1) return
    const target = knownTotalPages === undefined ? requestedPage : Math.min(requestedPage, knownTotalPages)
    setStatus('')
    if (target <= loadedPages || !hasMore || !fetchNextPage) {
      setPage(Math.min(target - 1, Math.max(loadedPages - 1, 0)))
      setInput(null)
      return
    }
    const current = ++sequence.value
    setJumping(true)
    try {
      const result = await readCursorPageTarget({ requestedPage: target, loadedPages, hasMore, fetchNextPage, isCurrent: () => current === sequence.value })
      if (result.cancelled) return
      setPage(result.targetPage - 1)
      setInput(null)
      setStatus(result.statusMessage)
    } catch {
      if (current === sequence.value) setStatus('读取失败，仍显示当前页，请重试。')
    } finally {
      if (current === sequence.value) setJumping(false)
    }
  }

  function changePageSize(size: number) {
    sequence.value++
    setPage(0)
    setInput(null)
    setStatus('')
    setJumping(false)
    onPageSizeChange(size)
  }

  return {
    pageIndex,
    footerProps: {
      pageSize,
      totalPages: knownTotalPages,
      canGoPrevious: pageIndex > 0,
      canGoNext: pageIndex < loadedPages - 1 || hasMore,
      loading: loading || jumping,
      jumpPageInput: input ?? String(pageIndex + 1),
      jumpStatus: status,
      onPageSizeChange: changePageSize,
      onJumpPageInputChange: setInput,
      onJumpPage: (event: FormEvent<HTMLFormElement>) => { event.preventDefault(); void navigate(Number(input ?? pageIndex + 1)) },
      onPrevious: () => { void navigate(pageIndex) },
      onNext: () => { void navigate(pageIndex + 2) },
    },
  }
}
