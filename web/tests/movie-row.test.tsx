import type { ComponentProps } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { ContextMenuTrigger } from '@/components/ui/context-menu'
import {
  LibraryMovieList,
  LibraryMovieRowView,
  type LibraryMovieRowData
} from '@/features/library/movie-row'

vi.mock('react', async importOriginal => {
  const actual = await importOriginal<typeof import('react')>()
  return {
    ...actual,
    useState: (initial: unknown) => [initial, vi.fn()]
  }
})

const movie: LibraryMovieRowData = {
  id: 7,
  code: 'ABP-123',
  title: '列表影片',
  cover: '/api/image?key=cover',
  rating: 8.5,
  actors: [{ name: '演员甲' }, { name: '演员乙' }],
  release_date: '2026-01-02',
  duration: 125,
  maker: { name: '片商A' },
  series: { name: '系列B' },
  source: '115',
  file_sources: ['115'],
  has_subtitle: true,
  finished: true,
  favorite: true,
  scrape_status: 'done'
}

test('list view renders headers and the extended movie fields', () => {
  const html = renderToStaticMarkup(<LibraryMovieList movies={[movie]} onPlay={() => {}} />)
  for (const text of [
    '影片',
    '演员',
    '片商',
    '系列',
    '发行日期',
    '评分',
    '标记',
    'ABP-123',
    '列表影片',
    '演员甲 / 演员乙',
    '片商A',
    '系列B',
    '2026-01-02',
    '125 分钟',
    '8.5',
    '115',
    '中文',
    '已看完'
  ]) {
    expect(html).toContain(text)
  }
  expect(html).toContain('aria-label="已收藏"')
  expect(html).not.toContain('片商 / 系列')
  expect(html).not.toContain('操作')
})

test('long catalogue codes keep their full value available as a tooltip', () => {
  const code = 'LONG-CODE-'.repeat(8)
  const html = renderToStaticMarkup(
    <LibraryMovieList movies={[{ id: 9, code, title: '长番号', rating: 0, actors: [] }]} />
  )
  expect(html).toContain(`title="${code}"`)
  expect(html).toContain('class="truncate"')
})

test('list view shows scrape and unrated state when data is missing', () => {
  const html = renderToStaticMarkup(
    <LibraryMovieList
      movies={[
        {
          id: 8,
          code: 'PENDING-001',
          title: '',
          rating: 0,
          actors: [],
          scrape_status: 'failed'
        }
      ]}
    />
  )
  expect(html).toContain('PENDING-001')
  expect(html).toContain('刮削失败')
  expect(html).toContain('—')
})

test('clicking a list row plays the movie', () => {
  const onPlay = vi.fn()
  const row = LibraryMovieRowView({ movie, onPlay })
  const triggerWrapper = row.props.children[0]
  expect(triggerWrapper.type).toBe(ContextMenuTrigger)
  const trigger = triggerWrapper.props.children as { type: string; props: ComponentProps<'div'> }
  expect(trigger.type).toBe('div')
  expect(trigger.props.role).toBe('button')
  trigger.props.onClick?.({} as never)
  expect(onPlay).toHaveBeenCalledWith(7)
})
