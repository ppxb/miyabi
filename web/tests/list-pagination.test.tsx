import { expect, test, vi } from 'vitest'

import { useListPagination } from '@/hooks/use-list-pagination'

vi.mock('react', () => ({
  useEffect: (effect: () => void) => effect(),
  useEffectEvent: (callback: unknown) => callback
}))

const settled = { isFetching: false, isPlaceholderData: false, isError: false }

test.each([
  { page: 9, total: 45, expected: 3 },
  { page: 2, total: 45, expected: 2 },
  { page: 9, total: 0, expected: 1 }
])('replaces an out-of-range page with $expected for $total records', ({ page, total, expected }) => {
  const change = vi.fn()
  const pagination = useListPagination(9, { page, total, limit: 20 }, settled, change)
  expect(pagination.page).toBe(expected)
  expect(change.mock.calls).toEqual([[expected, { replace: true }]])
})

test('only settled results can correct the page, and manual changes still push history', () => {
  const change = vi.fn()
  const data = { page: 2, total: 40, limit: 20 }
  for (const state of [{ isFetching: true }, { isPlaceholderData: true }, { isError: true }]) {
    expect(useListPagination(3, data, { ...settled, ...state }, change).page).toBe(3)
  }
  useListPagination(3, undefined, settled, change)
  const pagination = useListPagination(2, data, settled, change)
  expect(change).not.toHaveBeenCalled()
  pagination.onPageChange(1)
  expect(change.mock.calls).toEqual([[1]])
})
