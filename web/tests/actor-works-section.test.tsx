import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { MovieDetailDialogContext } from '@/features/movie-detail/dialog-context'
import { actorKeys } from '@/api/keys'

type WorksState = {
  data?: {
    total: number
    in_library_total?: number
    not_in_library_total?: number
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
      library_id?: number
    }>
  }
  isPending: boolean
  isError: boolean
  isFetching: boolean
  isPlaceholderData: boolean
  refetch: () => void
  error?: unknown
}

const state = vi.hoisted(() => ({
  current: null as WorksState | null,
  calls: [] as Array<{ actorKey: string; page: number; filter: string }>
}))

vi.mock('@/api/actors', () => ({
  ACTOR_WORKS_PAGE_SIZE: 8,
  useActorWorks: (actorKey: string, page: number, filter: string) => {
    state.calls.push({ actorKey, page, filter })
    return state.current
  }
}))

import { ActorWorksSection } from '@/features/actors/works-section'

function renderSection(
  actorKey: string,
  page: number,
  filter?: 'all' | 'in_library' | 'not_in_library'
) {
  return renderToStaticMarkup(
    <MovieDetailDialogContext value={() => undefined}>
      <ActorWorksSection
        actorKey={actorKey}
        page={page}
        filter={filter ?? 'all'}
        onPageChange={() => undefined}
        onFilterChange={() => undefined}
      />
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

test('waits for the requested page instead of clamping to a provisional total', () => {
  state.current = {
    data: { total: 9, page: 5, limit: 8, syncing: true, works: [] },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  }
  const html = renderSection('7', 5, 'not_in_library')
  expect(html).toContain('同步中')
  expect(html).not.toContain('上一页')
  expect(html).not.toContain('暂无未入库作品')
  state.current.data!.syncing = false
  expect(renderSection('7', 5, 'not_in_library')).toContain('上一页')
})

test('filmography cache keys share the actor detail prefix', () => {
  const key = actorKeys.works('7', 2)
  expect(key.slice(0, actorKeys.details.length)).toEqual([...actorKeys.details])
  expect(actorKeys.works('7', 2, 'in_library')).toEqual([
    'actors',
    'detail',
    '7',
    'works',
    'in_library',
    2
  ])
})

test('wraps only in-library works with the library context menu trigger', () => {
  state.current = {
    data: {
      total: 3,
      page: 1,
      limit: 8,
      works: [
        { code: 'IN-001', title: 'In Library', in_library: true, library_id: 11 },
        { code: 'IN-002', title: 'Missing ID', in_library: true },
        { code: 'OUT-001', title: 'Not In Library' }
      ]
    },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  }
  const html = renderSection('7', 1)
  expect((html.match(/data-slot="context-menu-trigger"/g) ?? []).length).toBe(1)
  expect(html).toContain('In Library')
  expect(html).toContain('Not In Library')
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

test('renders work filter tabs with library counts and sends the filter to the query', () => {
  const worksState = (title: string): WorksState => ({
    data: {
      total: 1,
      in_library_total: 1,
      not_in_library_total: 7,
      page: 1,
      limit: 8,
      works: [{ code: 'IN-001', title, in_library: title === 'Library Work' }]
    },
    isPending: false,
    isError: false,
    isFetching: false,
    isPlaceholderData: false,
    refetch: vi.fn()
  })

  state.current = worksState('Library Work')
  const all = renderSection('7', 1, 'all')
  expect(all).toContain('全部')
  expect(all).toContain('已入库')
  expect(all).toContain('未入库')
  expect(all).toMatch(/已入库<span[^>]*>1<\/span>/)
  expect(all).toMatch(/未入库<span[^>]*>7<\/span>/)
  expect(all).toContain('共 1 部')
  expect(all).toContain('Library Work')
  expect(state.calls.at(-1)).toEqual({ actorKey: '7', page: 1, filter: 'all' })

  state.current = worksState('Library Work')
  const inLibrary = renderSection('7', 1, 'in_library')
  expect(state.calls.at(-1)).toEqual({ actorKey: '7', page: 1, filter: 'in_library' })
  expect(inLibrary).toContain('Library Work')

  state.current = worksState('External Work')
  const notInLibrary = renderSection('7', 1, 'not_in_library')
  expect(state.calls.at(-1)).toEqual({ actorKey: '7', page: 1, filter: 'not_in_library' })
  expect(notInLibrary).toContain('External Work')
})
