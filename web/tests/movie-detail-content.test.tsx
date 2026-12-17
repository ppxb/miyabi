import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterContextProvider
} from '@tanstack/react-router'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'

import { useRecordMovieView } from '@/api/browse-history'
import { imageURL } from '@/api/client'
import { useDiscoverMagnets, useDiscoverMovie } from '@/api/discover'
import { useJavDBStatus } from '@/api/javdb'
import { useLibraryMovie, type LibraryMovieDetail } from '@/api/library'
import { movieStateKeys } from '@/api/keys'
import { LibraryPlayerDialogProvider } from '@/features/library/player-dialog-lazy'
import { MovieDetailContent } from '@/features/movie-detail/content'
import { MovieMagnets } from '@/features/movie-detail/magnets'
import { MovieMetadata } from '@/features/movie-detail/metadata'

vi.mock('@/api/discover', () => ({
  useDiscoverMovie: vi.fn(),
  useDiscoverMagnets: vi.fn()
}))
vi.mock('@/api/browse-history', () => ({ useRecordMovieView: vi.fn() }))
vi.mock('@/api/javdb', () => ({ useJavDBStatus: vi.fn() }))
vi.mock('@/api/library', () => ({ useLibraryMovie: vi.fn() }))
vi.mock('@/features/movie-detail/magnets', () => ({ MovieMagnets: vi.fn(() => null) }))

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(useJavDBStatus, { partial: true }).mockReturnValue({ isPending: true })
  vi.mocked(useDiscoverMovie).mockReturnValue({ isPending: true } as ReturnType<
    typeof useDiscoverMovie
  >)
})

test.each([true, false])('metadata search links with authenticated=%s', authenticated => {
  vi.mocked(useJavDBStatus, { partial: true }).mockReturnValue({
    isSuccess: true,
    data: { configured: true, authenticated }
  })
  const router = createRouter({ routeTree: createRootRoute(), history: createMemoryHistory() })
  const movie = {
    maker: { name: 'Maker' },
    series: { provider: 'javbus', name: 'Series & Co' },
    actors: [{ name: '演员甲' }, { name: '演员乙' }],
    director: { name: 'Director' },
    tags: [{ provider: 'avwho', name: 'ドラマ' }]
  }
  const html = renderToStaticMarkup(
    <RouterContextProvider router={router}>
      <MovieMetadata movie={movie} />
    </RouterContextProvider>
  )
  const links = Array.from(html.matchAll(/href="([^"]+)"/g), match => {
    const url = new URL(match[1] ?? '', 'http://localhost')
    expect(url.pathname).toBe('/search')
    return url.searchParams.get('q')
  })
  expect(links).toEqual(authenticated ? ['Series & Co', '演员甲', '演员乙', 'ドラマ'] : [])
  expect(html).toContain('Maker')
  expect(html).toContain('Director')
})

test('saved library metadata renders without a catalogue lookup', () => {
  vi.mocked(useLibraryMovie, { partial: true }).mockReturnValue({
    data: {
      library_id: 42,
      id: '',
      code: 'ABP-123',
      title: 'Saved title',
      origin_title: '',
      cover: '',
      thumbnail: '',
      release_date: '2026-01-01',
      duration: 120,
      rating: 4.2,
      rating_source: 'fanza',
      rating_max: 5,
      actors: [
        {
          provider: 'fanza',
          id: 'actor',
          name: 'Saved actor',
          gender: 'female',
          avatar: ''
        }
      ],
      tags: [{ provider: 'fanza', id: 'genre', name: 'Saved tag', category_id: '' }],
      preview_images: [],
      preview_video: '',
      magnets_count: 0,
      has_subtitle: true,
      has_cracked: true,
      has_preview: false,
      actor_movies: [],
      related_movies: [],
      scrape_status: 'done',
      zone: 'censored'
    } satisfies LibraryMovieDetail,
    isPending: false
  })
  const html = renderToStaticMarkup(
    <LibraryPlayerDialogProvider>
      <MovieDetailContent movie={{ libraryId: 42, code: 'ABP-123' }} />
    </LibraryPlayerDialogProvider>
  )
  expect(useLibraryMovie).toHaveBeenCalledWith(42)
  expect(useDiscoverMovie).not.toHaveBeenCalled()
  expect(useDiscoverMagnets).toHaveBeenCalledWith('ABP-123', 'ABP-123', undefined)
  expect(vi.mocked(MovieMagnets).mock.calls[0]![0].code).toBe('ABP-123')
  expect(useRecordMovieView).not.toHaveBeenCalled()
  expect(html).toContain('Saved title')
  expect(html).toContain('播放')
  expect(html).toContain('中文')
  expect(html).toContain('无码')
  expect(html).toContain('Saved actor')
  expect(html).toContain('评分')
  expect(html).not.toContain('FANZA 评分')
  expect(html).not.toContain('JavDB 评分')
  expect(html).not.toContain('href=')
})

test('library preview URLs keep their own provider route and revision', () => {
  const url = '/api/library/movies/42/previews/0?v=123456'
  expect(imageURL(url)).toBe(url)
  expect(imageURL('/api/image?t=payload.signature', 320)).toBe('/api/image?t=payload.signature&w=320')
  expect(imageURL('https://image.example/preview.jpg')).toBe('https://image.example/preview.jpg')
  expect(imageURL('/api/library/movies/42/previews/0/../../other')).toBe('/api/library/movies/42/previews/0/../../other')
})

test('library magnets wait for the saved detail instead of using a stale target code', () => {
  vi.mocked(useLibraryMovie, { partial: true }).mockReturnValue({ isPending: true })
  renderToStaticMarkup(<MovieDetailContent movie={{ libraryId: 42, code: 'ABP-123' }} />)
  expect(useLibraryMovie).toHaveBeenCalledWith(42)
  expect(useDiscoverMagnets).not.toHaveBeenCalled()
})

test('known identities open details by id', () => {
  renderToStaticMarkup(<MovieDetailContent movie={{ id: 'catalogue-movie' }} />)
  expect(useDiscoverMovie).toHaveBeenCalledWith('catalogue-movie', undefined, undefined)
})

test('code targets wait for the detail to resolve a JavDB id before fetching magnets', () => {
  renderToStaticMarkup(<MovieDetailContent movie={{ code: 'ABP-123' }} />)
  expect(useDiscoverMovie).toHaveBeenCalledWith('ABP-123', 'ABP-123', undefined)
  expect(useDiscoverMagnets).toHaveBeenCalledWith('', undefined, undefined)
  expect(useRecordMovieView).toHaveBeenCalledWith('ABP-123')
})

test('identified targets forward the known JavDB id to the magnet lookup', () => {
  renderToStaticMarkup(
    <MovieDetailContent movie={{ id: 'catalogue-movie', code: 'ABP-123', javdbId: 'JAVDB-1' }} />
  )
  expect(useDiscoverMovie).toHaveBeenCalledWith('catalogue-movie', 'ABP-123', 'JAVDB-1')
  expect(useDiscoverMagnets).toHaveBeenCalledWith('ABP-123', 'ABP-123', 'JAVDB-1')
})

test.each([undefined, 'found'])('loaded details forward the resolved id during refresh (%s)', id => {
  vi.mocked(useDiscoverMovie, { partial: true }).mockReturnValue({
    data: {
      id: 'ABP-123',
      code: 'ABP-123',
      title: 'Title',
      origin_title: '',
      cover: '',
      thumbnail: '',
      release_date: '',
      release_status: 'unknown',
      duration: 0,
      rating: 0,
      preview_video: '',
      magnets_count: 0,
      has_subtitle: false,
      has_preview: false,
      zone: 'unknown',
      actors: [],
      tags: [],
      preview_images: [],
      actor_movies: [],
      related_movies: [],
      sources: id ? [{ provider: 'javdb', id }] : []
    },
    isFetching: true,
    isPending: false
  })
  vi.mocked(useDiscoverMagnets, { partial: true }).mockReturnValue({ isPending: true })
  const client = new QueryClient()
  const renderDetail = () => renderToStaticMarkup(
    <QueryClientProvider client={client}>
      <LibraryPlayerDialogProvider>
        <MovieDetailContent movie={{ code: 'ABP-123' }} />
      </LibraryPlayerDialogProvider>
    </QueryClientProvider>
  )
  expect(renderDetail()).not.toContain('播放')
  client.setQueryData(movieStateKeys.movie('ABP-123'), { state: 'in_library', library_id: 42 })
  const html = renderDetail()
  expect(html).toContain('已入库')
  expect(html).toContain('播放')
  expect(useDiscoverMagnets).toHaveBeenCalledWith('ABP-123', 'ABP-123', id)
})
