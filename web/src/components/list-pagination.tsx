import { getPageNumbers } from '@/lib/pagination'
import {
  Pagination,
  PaginationContent,
  PaginationEllipsis,
  PaginationItem,
  PaginationLink,
  PaginationNext,
  PaginationPrevious
} from '@/components/ui/pagination'

export function ListPagination({
  page,
  totalPages,
  hasMore,
  disabled,
  scrollToTop = true,
  onPageChange
}: {
  page: number
  totalPages?: number
  hasMore?: boolean
  disabled: boolean
  scrollToTop?: boolean
  onPageChange: (page: number) => void
}) {
  function changePage(nextPage: number) {
    onPageChange(nextPage)
    if (scrollToTop) window.scrollTo({ top: 0, behavior: 'smooth' })
  }

  const compactStart = Math.max(1, Math.min(page - 1, (totalPages ?? page) - 2))

  function renderPage(item: number) {
    const active = item === page
    const compact = item >= compactStart && item < compactStart + 3
    return (
      <PaginationItem key={item} className={compact ? undefined : 'max-sm:hidden'}>
        <PaginationLink
          size="default"
          className="min-w-8 px-2 tabular-nums"
          isActive={active}
          disabled={disabled}
          onClick={active ? undefined : () => changePage(item)}
        >
          {item}
        </PaginationLink>
      </PaginationItem>
    )
  }

  const totalBased = totalPages !== undefined
  const lastPage = totalBased ? page >= totalPages : !hasMore
  const singlePage = page <= 1 && (totalBased ? totalPages <= 1 : !hasMore)
  if (singlePage) return null

  const items = totalPages === undefined ? [page] : getPageNumbers(page, totalPages)

  return (
    <Pagination className="py-3">
      <PaginationContent>
        <PaginationItem>
          <PaginationPrevious
            text="上一页"
            disabled={page <= 1 || disabled}
            onClick={() => changePage(page - 1)}
          />
        </PaginationItem>

        {items.map(item =>
          typeof item === 'number' ? (
            renderPage(item)
          ) : (
            <PaginationItem key={item} className="max-sm:hidden">
              <PaginationEllipsis />
            </PaginationItem>
          )
        )}

        <PaginationItem>
          <PaginationNext
            text="下一页"
            disabled={disabled || lastPage}
            onClick={() => changePage(page + 1)}
          />
        </PaginationItem>
      </PaginationContent>
    </Pagination>
  )
}
