import { QueryClient, QueryObserver, useQuery } from '@tanstack/react-query'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'

import { usePreviewSubtitle, type SubtitleOffer } from '@/api/subtitles'

vi.mock('@tanstack/react-query', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useQuery: vi.fn()
}))

function options(url: string | null) {
  const offer: SubtitleOffer | null = url ? {
    url, provider: 'online', name: url, language: 'zh-CN', version: '', format: 'srt'
  } : null
  function Probe() { usePreviewSubtitle(7, offer); return null }
  renderToStaticMarkup(<Probe />)
  return vi.mocked(useQuery).mock.calls.at(-1)![0]
}

test('switching preview aborts the old request and late data cannot replace the current offer', async () => {
  const pending = new Map<string, { resolve: (response: Response) => void; signal: AbortSignal }>()
  vi.spyOn(globalThis, 'fetch').mockImplementation((_path, init) => new Promise(resolve => {
    const offer = JSON.parse(String(init?.body))
    pending.set(offer.url, { resolve, signal: init?.signal as AbortSignal })
  }))
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: Infinity } } })
  const observer = new QueryObserver(client, options('A'))
  const unsubscribe = observer.subscribe(() => {})
  observer.setOptions(options('B'))
  expect(pending.get('A')!.signal.aborted).toBe(true)
  pending.get('B')!.resolve(new Response(JSON.stringify({ cues: 2 })))
  await vi.waitFor(() => expect(observer.getCurrentResult().data).toEqual({ cues: 2 }))
  pending.get('A')!.resolve(new Response(JSON.stringify({ cues: 1 })))
  await Promise.resolve()
  expect(observer.getCurrentResult().data).toEqual({ cues: 2 })
  observer.setOptions(options(null))
  expect(observer.getCurrentResult().data).toBeUndefined()
  expect(pending.size).toBe(2)
  unsubscribe()
  client.clear()
})
