import { useState } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { QueryClient, QueryObserver, useQuery } from '@tanstack/react-query'
import { beforeEach, expect, onTestFinished, test, vi } from 'vitest'

import { useDataInfo } from '@/api/data'
import { useEmbyConfig, useJellyfinConfig } from '@/api/emby'
import { useNetworkConfig } from '@/api/network'
import { useServerConfig } from '@/api/server-settings'
import { useSubscriptionSettings } from '@/api/subscription-settings'
import { useSettingsForm } from '@/features/settings/use-settings-form'

// Feed each hook's actual options into QueryObserver to test remounts without a browser.
vi.mock('@tanstack/react-query', async importOriginal => ({
  ...(await importOriginal<typeof import('@tanstack/react-query')>()),
  useQuery: vi.fn()
}))

beforeEach(() => {
  vi.clearAllMocks()
  vi.useFakeTimers()
  vi.stubGlobal('window', { location: { origin: 'http://localhost' } })
})

type Config = { enabled: boolean; url: string; path?: string }
type FormState = ReturnType<typeof useSettingsForm<Config, Config>>

function renderUpdates(steps: Array<[Config, (state: FormState) => void]>) {
  function Form() {
    const [index, setIndex] = useState(0)
    const [config, check] = steps[index]!
    const state = useSettingsForm(config, value => value)
    check(state)
    if (index + 1 < steps.length) setIndex(index + 1)
    return null
  }
  renderToStaticMarkup(<Form />)
}

test('refreshes untouched fields and releases an edit when reverted', () => {
  const initial = { enabled: true, url: 'original' }
  const refreshed = { enabled: false, url: 'remote' }
  renderUpdates([
    [initial, state => state.updateFields({ url: 'local' })],
    [
      refreshed,
      state => {
        expect(state.form).toEqual({ enabled: false, url: 'local' })
        expect(state.isDirty).toBe(true)
        state.updateFields({ url: refreshed.url })
      }
    ],
    [
      initial,
      state => {
        expect(state.form).toEqual(initial)
        expect(state.isDirty).toBe(false)
      }
    ]
  ])
})

test('keeps edits through optimistic updates and rollback until save succeeds', () => {
  const initial = { enabled: false, url: '' }
  const optimistic = { enabled: true, url: 'local' }
  const saved = { enabled: true, url: 'http://local' }
  renderUpdates([
    [
      initial,
      state => {
        state.updateFields({ enabled: true })
        state.updateFields({ url: 'local' })
      }
    ],
    [optimistic, state => expect(state.isDirty).toBe(false)],
    [
      initial,
      state => {
        expect(state.form).toEqual(optimistic)
        expect(state.isDirty).toBe(true)
        state.reset()
      }
    ],
    [
      saved,
      state => {
        expect(state.form).toEqual(saved)
        expect(state.isDirty).toBe(false)
      }
    ]
  ])
})

test('keeps related edits together while other fields follow the cache', () => {
  const initial = { enabled: true, url: 'original', path: 'first' }
  const refreshed = { enabled: false, url: 'remote', path: 'second' }
  renderUpdates([
    [initial, state => state.updateFields({ url: 'local', path: state.form.path })],
    [
      refreshed,
      state => {
        expect(state.form).toEqual({ enabled: false, url: 'local', path: 'first' })
        state.updateFields({ url: refreshed.url, path: refreshed.path })
      }
    ],
    [initial, state => expect(state.form).toEqual(initial)]
  ])
})

test('releasing the enable switch preserves other edits through a failed disable', () => {
  const disabled = { enabled: false, url: 'original' }
  const enabled = { ...disabled, enabled: true }
  renderUpdates([
    [
      disabled,
      state => {
        state.updateFields({ enabled: true })
        state.updateFields({ url: 'local' })
      }
    ],
    [enabled, state => state.resetFields('enabled')],
    [disabled, state => expect(state.form.enabled).toBe(false)],
    [enabled, state => expect(state.form).toEqual({ enabled: true, url: 'local' })]
  ])
})

test.each([
  { name: 'network', useConfig: useNetworkConfig, path: '/api/settings/network' },
  { name: 'Emby', useConfig: useEmbyConfig, path: '/api/settings/emby' },
  { name: 'Jellyfin', useConfig: useJellyfinConfig, path: '/api/settings/jellyfin' },
  { name: 'server address', useConfig: useServerConfig, path: '/api/settings/server' },
  { name: 'subscriptions', useConfig: useSubscriptionSettings, path: '/api/settings/subscription' },
  { name: 'cache statistics', useConfig: useDataInfo, path: '/api/settings/system' }
])(
  '$name reuses fresh data but refreshes expired or invalidated data',
  async ({ useConfig, path }) => {
    function Config() {
      useConfig()
      return null
    }
    renderToStaticMarkup(<Config />)
    const options = vi.mocked(useQuery).mock.calls.at(-1)![0]
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const fetch = vi.fn<typeof globalThis.fetch>().mockImplementation(async url => {
      expect(url).toBe(path)
      return Response.json({})
    })
    vi.stubGlobal('fetch', fetch)
    let unsubscribe = () => {}
    function mount() {
      const observer = new QueryObserver(client, options)
      unsubscribe = observer.subscribe(() => {})
    }
    onTestFinished(() => {
      unsubscribe()
      client.clear()
    })

    mount()
    await vi.advanceTimersByTimeAsync(0)
    expect(fetch).toHaveBeenCalledTimes(1)
    unsubscribe()

    await vi.advanceTimersByTimeAsync(14_999)
    mount()
    await vi.advanceTimersByTimeAsync(0)
    expect(fetch).toHaveBeenCalledTimes(1)
    unsubscribe()

    await vi.advanceTimersByTimeAsync(1)
    mount()
    await vi.advanceTimersByTimeAsync(0)
    expect(fetch).toHaveBeenCalledTimes(2)

    // Mutation failures must still reconcile immediately, even while the cache is fresh.
    await client.invalidateQueries({ queryKey: options.queryKey })
    expect(fetch).toHaveBeenCalledTimes(3)
  }
)
