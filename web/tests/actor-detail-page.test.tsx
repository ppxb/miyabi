import { Navigate } from '@tanstack/react-router'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import type { ActorDetail } from '@/api/actors'

type DetailState = {
  data?: ActorDetail
  isPending: boolean
  isError: boolean
  isFetching: boolean
  error?: unknown
  refetch: () => void
}

const state = vi.hoisted(() => ({ current: null as DetailState | null }))

vi.mock('@tanstack/react-router', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-router')>()),
  Navigate: vi.fn(() => null)
}))

vi.mock('@/api/actors', () => ({
  ACTOR_WORKS_PAGE_SIZE: 8,
  useActorDetail: () => state.current
}))

vi.mock('@/features/actors/follow-button', () => ({
  FollowButton: () => null
}))

vi.mock('@/features/actors/works-section', () => ({
  ActorWorksSection: () => null
}))

vi.mock('@/components/page-back-button', () => ({
  PageBackButton: () => null
}))

import { ActorDetailPage } from '@/features/actors/detail-page'

function actor(overrides: Partial<ActorDetail> = {}): ActorDetail {
  return {
    key: '28',
    name: '成望るか',
    avatar: '/api/actors/28/avatar',
    movie_count: 1,
    sources: [{ provider: 'fanza', source_id: '1093616', name: '成望るか' }],
    aliases: [],
    names: ['成望るか'],
    image_count: 0,
    source_links: [
      { provider: 'avactress', url: 'https://avactress.net/actress/1093616/' },
      { provider: 'minnano-av', url: 'https://www.minnano-av.com/actress192120.html' }
    ],
    enriched: true,
    ...overrides
  }
}

function renderDetail(value: ActorDetail, actorKey = value.key) {
  state.current = {
    data: value,
    isPending: false,
    isError: false,
    isFetching: false,
    refetch: vi.fn()
  }
  return renderToStaticMarkup(
    <ActorDetailPage actorKey={actorKey} worksPage={1} onWorksPageChange={() => undefined} />
  )
}

test('shows badge-check and source badge links for an enriched actor with both providers', () => {
  const html = renderDetail(actor())
  expect(html).toContain('成望るか')
  expect(html).toContain('lucide-badge-check')
  expect(html).not.toContain('库内')
  expect(html).toContain('AVACTRESS')
  expect(html).toContain('MINNANO-AV')
  expect(html).toContain('href="https://avactress.net/actress/1093616/"')
  expect(html).toContain('href="https://www.minnano-av.com/actress192120.html"')
  expect(html).toContain('lucide-arrow-up-right')
  expect(html).toContain('target="_blank"')
  expect(html).not.toContain('lucide-external-link')
})

test('uses enrichment status independently of the number of source links', () => {
  expect(renderDetail(actor({ enriched: false, enriching: false }))).not.toContain(
    'lucide-badge-check'
  )
  expect(renderDetail(actor({ enriched: true, enriching: true }))).not.toContain(
    'lucide-badge-check'
  )
  expect(renderDetail(actor({ enriched: true }))).toContain('lucide-badge-check')
  expect(
    renderDetail(
      actor({
        source_links: [{ provider: 'avactress', url: 'https://avactress.net/actress/1093616/' }]
      })
    )
  ).toContain('lucide-badge-check')
  expect(renderDetail(actor({ enriched: undefined }))).not.toContain('lucide-badge-check')
})

test('replaces a merged actor URL without dropping the works search or resetting scroll', () => {
  renderDetail(actor(), '17')
  expect(vi.mocked(Navigate).mock.calls.at(-1)?.[0]).toMatchObject({
    to: '/actors/$key',
    params: { key: '28' },
    search: true,
    replace: true,
    resetScroll: false
  })
})
