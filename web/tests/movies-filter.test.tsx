import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { ApiError } from '@/api/client'
import type { LibraryFilterOptions } from '@/api/library'
import { MovieFilterBar } from '@/features/movies/filter-bar'

const query = vi.hoisted(() => vi.fn())
vi.mock('@/api/library', () => ({ useLibraryFilterOptions: query }))

function renderFilters(data?: LibraryFilterOptions, error?: ApiError) {
  query.mockReturnValue({ data, error, isPending: !data && !error, isError: Boolean(error) })
  return renderToStaticMarkup(
    <MovieFilterBar value={{ makerNames: ['ABC, Inc.'] }} onChange={vi.fn()} />
  )
}

test('pending options keep the search and reset controls available', () => {
  const html = renderFilters()
  expect(html).toContain('正在加载影片筛选项')
  expect(html).toContain('搜索番号或标题')
  expect(html).toContain('清除')
  expect(html).not.toContain('制片商')
})

test('failed options show the API message and a retry action', () => {
  const html = renderFilters(undefined, new ApiError('读取失败', 500))
  expect(html).toContain('读取失败')
  expect(html).toContain('重试筛选项')
  expect(html).not.toContain('制片商')
})

test('cached options remain available when refreshing fails', () => {
  const data = { actors: [], makers: [{ id: 'ABC, Inc.', name: 'ABC, Inc.' }], series: [] }
  const html = renderFilters(data, new ApiError('刷新失败', 500))
  expect(html).toContain('制片商(1)')
  expect(html).toContain('重试筛选项')
  expect(renderFilters(data)).not.toContain('重试筛选项')
})
