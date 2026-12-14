import { useEffect, useEffectEvent } from 'react'

import { totalPages } from '@/lib/pagination'

type PageData = { page: number; total: number; limit: number }
type QueryState = { isFetching: boolean; isPlaceholderData: boolean; isError: boolean }

export function useListPagination(
  page: number,
  data: PageData | undefined,
  { isFetching, isPlaceholderData, isError }: QueryState,
  onPageChange: (page: number, options?: { replace?: boolean }) => void
) {
  const pageCount = data ? totalPages(data.total, data.limit) : 1
  const currentPage =
    data && !isFetching && !isPlaceholderData && !isError
      ? Math.max(1, Math.min(page, data.page, pageCount))
      : page

  const replacePage = useEffectEvent((next: number) => onPageChange(next, { replace: true }))
  useEffect(() => {
    if (currentPage !== page) replacePage(currentPage)
  }, [currentPage, page])

  return { page: currentPage, totalPages: pageCount, disabled: isFetching, onPageChange }
}
