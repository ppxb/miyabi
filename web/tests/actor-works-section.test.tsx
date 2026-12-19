import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { MovieDetailDialogContext } from '@/features/movie-detail/dialog-context'
import { actorKeys } from '@/api/keys'

type WorksState = {
  data?: {
    total: number
    page: number
    limit: number
    syncing?: boolean
    works: Array<{
      code: string
      title: string
      cover?: string
      release_date?: string
      source_url?: string
      in_library?: boolean
    }>
  }
  isPending: boolean
  isError: boolean
  isFetching: boolean
  isPlaceholderData: boolean
  refetch: () => void
  error?: unknown
}

const state = vi.hoisted(() => ({ current: null as WorksState | null }))

vi.mock('@/api/actors', () => ({
  ACTOR_WORKS_PAGE_SIZE: 8,
  useActorWorks: () => state.current
}))

import { ActorWorksSection } from '@/features/actors/works-section'

function renderSection(actorKey: string, page: number) {
  return renderToStaticMarkup(
    <MovieDetailDialogContext value={() => undefined}>
      <ActorWorksSection actorKey={actorKey} page={page} onPageChange={() => undefined} />
    </MovieDetailDialogContext>
  )
}

test('renders one page of works as in-app movie cards with the total count', () => {
  state.current = {
    data: {
      total: 289,
      page: 2,
      limit: 8,
      works: Array.from({ length: 8 }, (_, index) => ({
        code: `OFJE-${String(index + 1).padStart(3, '0')}`,
        title: `Title ${index + 1}`,
        cover: `/api/image?t=cover${index}`,
        release_date: '2026-01-01',
        source_url: `https://avactress.net/work/videoa/test${index}/`,
        in_library: index === 0
      }))
    },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  }
  const html = renderSection('7', 2)
  expect(html).toContain('出演作品')
  expect(html).toContain('共 289 部')
  expect(html).toContain('Title 1')
  expect(html).toContain('2026-01-01')
  expect(html).toContain('已入库')
  expect((html.match(/role="button"/g) ?? []).length).toBe(8)
  expect(html).not.toContain('avactress.net')
  expect(html).not.toContain('target="_blank"')
})

test('shows a syncing skeleton instead of empty state while the filmography syncs', () => {
  state.current = {
    data: { total: 0, page: 1, limit: 8, syncing: true, works: [] },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  }
  const html = renderSection('7', 1)
  expect(html).toContain('同步中')
  expect(html).not.toContain('暂无出演作品')
})

test('filmography cache keys share the actor detail prefix', () => {
  const key = actorKeys.works('7', 2)
  expect(key.slice(0, actorKeys.details.length)).toEqual([...actorKeys.details])
})

test('renders an inline empty state when the actor has no filmography', () => {
  state.current = {
    data: { total: 0, page: 1, limit: 8, works: [] },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  }
  const html = renderSection('7', 1)
  expect(html).toContain('共 0 部')
  expect(html).toContain('暂无出演作品')
})

test('keeps pagination visible when an out-of-range page has no works', () => {
  state.current = {
    data: { total: 45, page: 6, limit: 8, works: [] },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  }
  const html = renderSection('7', 6)
  expect(html).toContain('共 45 部')
  expect(html).not.toContain('暂无出演作品')
  expect(html).toContain('上一页')
})
