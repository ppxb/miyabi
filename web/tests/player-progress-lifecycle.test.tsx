import type { PropsWithChildren } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { beforeEach, expect, test, vi } from 'vitest'
import { toast } from 'sonner'

import { refreshCardBadges } from '@/api/history'
import type { Playback } from '@/api/play'
import { LibraryPlayerBody } from '@/features/library/player-dialog'

const state = vi.hoisted(() => ({
  effects: [] as Array<() => void | (() => void)>,
  player: {
    state: { currentTime: 1, duration: 100, playbackRate: 1, paused: false },
    seek: vi.fn(), setPlaybackRate: vi.fn(), pause: vi.fn(),
    subscribe: () => () => {}
  }
}))
vi.mock('sonner', () => ({ toast: { dismiss: vi.fn(), error: vi.fn() } }))
vi.mock('react', async importOriginal => ({
  ...(await importOriginal<typeof import('react')>()),
  useEffect: (effect: () => void | (() => void)) => { state.effects.push(effect) },
  useEffectEvent: (callback: unknown) => callback
}))
vi.mock('@tanstack/react-query', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useQueryClient: () => ({})
}))
vi.mock('@/api/library', () => ({ useLibraryMovie: () => ({}) }))
vi.mock('@/api/subtitles', () => ({ useMovieSubtitles: () => ({ data: [] }) }))
vi.mock('@/api/play', async importOriginal => ({
  ...(await importOriginal<typeof import('@/api/play')>()), usePlayQualities: () => ({})
}))
vi.mock('@/api/history', () => ({ refreshCardBadges: vi.fn().mockResolvedValue(undefined) }))
vi.mock('@videojs/react/video', () => ({
  usePlayer: (selector?: (store: typeof state.player.state) => unknown) =>
    selector ? selector(state.player.state) : state.player,
  VideoPlayer: ({ children }: PropsWithChildren) => children,
  Video: () => null
}))
vi.mock('@videojs/react/i18n', () => ({ I18nProvider: ({ children }: PropsWithChildren) => children }))
vi.mock('@videojs/react/media/hlsjs-video', () => ({ HlsJsVideo: () => null }))
vi.mock('@/components/videojs/video/skin', () => ({ VideoSkin: ({ children }: PropsWithChildren) => children }))

const generation = '01900000-0000-7000-8000-000000000001'

function mount(resume = false) {
  const playback = {
    id: 'session', file_id: 'file', progress_generation: generation,
    sources: [{ src: '/video', type: 'video/mp4', label: 'direct' }],
    source: { account_id: 'local' },
    ...(resume ? { resume: { file_id: 'file', position: 60, duration: 100 } } : {})
  } as Playback
  renderToStaticMarkup(<LibraryPlayerBody movieId={7} open surfaceRef={{ current: null }}
    playback={{ data: playback } as Parameters<typeof LibraryPlayerBody>[0]['playback']} />)
  const cleanups = state.effects.map(effect => effect()).filter((cleanup): cleanup is () => void => !!cleanup)
  return () => cleanups.forEach(cleanup => cleanup())
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.useFakeTimers()
  vi.stubGlobal('window', { addEventListener: vi.fn(), removeEventListener: vi.fn(), location: { origin: 'http://localhost' } })
  state.effects = []
  state.player.state = { currentTime: 1, duration: 100, playbackRate: 1, paused: false }
})

test('closing during a delayed resume seek never replaces the saved position with the pre-seek position', async () => {
  let finishSeek!: (time: number) => void
  state.player.seek.mockImplementation(() => new Promise(resolve => { finishSeek = resolve }))
  const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(null, { status: 204 }))
  const close = mount(true)
  expect(state.player.seek).toHaveBeenCalledWith(60)
  state.player.state.currentTime = 0
  state.player.state.duration = 0
  close()
  await vi.runAllTimersAsync()
  const positions = fetch.mock.calls.map(([, init]) => JSON.parse(String(init?.body)).position)
  expect(positions.length).toBeGreaterThan(0)
  expect(positions.every(position => position === 60)).toBe(true)
  finishSeek(60)
  await Promise.resolve()
})

test('closing waits for the queued final save before refreshing card badges', async () => {
  const pending: Array<() => void> = []
  vi.spyOn(globalThis, 'fetch').mockImplementation(() => new Promise(resolve => {
    pending.push(() => resolve(new Response(null, { status: 204 })))
  }))
  const close = mount()
  expect(pending).toHaveLength(1)
  state.player.state.currentTime = 30
  close()
  expect(refreshCardBadges).not.toHaveBeenCalled()
  pending[0]!()
  await vi.runAllTimersAsync()
  expect(pending).toHaveLength(2)
  expect(refreshCardBadges).not.toHaveBeenCalled()
  pending[1]!()
  await vi.runAllTimersAsync()
  expect(toast.error).not.toHaveBeenCalled()
  await vi.waitFor(() => expect(refreshCardBadges).toHaveBeenCalledOnce())
})
