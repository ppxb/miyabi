import assert from 'node:assert/strict'
import { test, vi } from 'vitest'

import {
  externalPlayerName,
  externalPlayerPlayLabel,
  launchExternalPlayer,
  potPlayerURL,
  resolveExternalPlayerURL,
  senPlayerURL,
  setWindowsExternalPlayer,
  windowsExternalPlayer
} from '@/lib/external-player'

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() }
}))

test('senPlayerURL encodes the video URL, title and optional subtitle', () => {
  const videoURL = 'http://192.168.1.2:8080/api/strm/play/115-f1/file.mp4?token=t'
  const subtitleURL = 'http://192.168.1.2:8080/api/subtitle-file/9?token=t'
  const url = senPlayerURL(
    {
      url: 'miyabi-mpv://play?u=x',
      video_url: videoURL,
      relay_url: videoURL,
      subtitle_url: subtitleURL
    },
    'ABP-001'
  )
  assert.equal(
    url,
    `senplayer://x-callback-url/play?url=${encodeURIComponent(videoURL)}&name=ABP-001&sub=${encodeURIComponent(subtitleURL)}`
  )
})

test('senPlayerURL omits name and subtitle when absent', () => {
  const link = {
    url: 'miyabi-mpv://play?u=x',
    video_url: 'http://miyabi.test/stream',
    relay_url: ''
  }
  assert.equal(
    senPlayerURL(link),
    `senplayer://x-callback-url/play?url=${encodeURIComponent('http://miyabi.test/stream')}`
  )
})

const link = {
  url: 'miyabi-mpv://play?u=x',
  video_url: 'http://miyabi.test/api/strm/play/f1?token=t',
  relay_url: 'http://miyabi.test/api/strm/play/f1?token=t'
}

function stubNavigator(userAgent: string, platform = '', maxTouchPoints = 0) {
  vi.stubGlobal('navigator', { userAgent, platform, maxTouchPoints })
}

test('resolves SenPlayer on iOS, Android and macOS, MPV on Windows and a copy URL elsewhere', async () => {
  vi.stubGlobal('window', { location: { origin: 'http://miyabi.test' } })
  const fetch = vi
    .spyOn(globalThis, 'fetch')
    .mockImplementation(async () => new Response(JSON.stringify(link)))

  stubNavigator('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X)', 'iPhone', 5)
  const ios = await resolveExternalPlayerURL(3, 'ABP-001')
  assert.deepEqual(ios, { url: senPlayerURL(link, 'ABP-001'), player: 'SenPlayer' })
  assert.equal(
    String(fetch.mock.calls[0]![0]),
    '/api/mpv-link?movie_id=3&origin=http%3A%2F%2Fmiyabi.test'
  )

  stubNavigator(
    'Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36'
  )
  assert.deepEqual(await resolveExternalPlayerURL(3, 'ABP-001'), {
    url: senPlayerURL(link, 'ABP-001'),
    player: 'SenPlayer'
  })
  assert.equal(externalPlayerName(), 'SenPlayer')
  assert.equal(externalPlayerPlayLabel(), '使用 SenPlayer 播放')

  stubNavigator(
    'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    'MacIntel'
  )
  assert.deepEqual(await resolveExternalPlayerURL(3, 'ABP-001'), {
    url: senPlayerURL(link, 'ABP-001'),
    player: 'SenPlayer'
  })

  stubNavigator('Mozilla/5.0 (Windows NT 10.0; Win64; x64)', 'Win32')
  const desktop = await resolveExternalPlayerURL(3, 'ABP-001')
  assert.deepEqual(desktop, { url: link.url, player: 'MPV' })
  assert.equal(externalPlayerPlayLabel(), '使用 MPV 播放')

  stubNavigator(
    'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36',
    'Linux x86_64'
  )
  assert.deepEqual(await resolveExternalPlayerURL(3, 'ABP-001'), {
    url: link.video_url,
    player: null
  })
  assert.equal(externalPlayerName(), null)
  assert.equal(externalPlayerPlayLabel(), '复制播放链接')

  vi.restoreAllMocks()
})

test('Windows launches PotPlayer through the bridge when it is the preferred player', async () => {
  const stored = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => stored.get(key) ?? null,
    setItem: (key: string, value: string) => {
      stored.set(key, value)
    }
  })
  vi.stubGlobal('window', { location: { origin: 'http://miyabi.test' } })
  const withSub = {
    ...link,
    video_url: 'http://miyabi.test/api/strm/play/f1?token=t&x=1',
    subtitle_url: 'http://miyabi.test/api/subtitle-file/9?token=t'
  }
  vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(withSub)))
  stubNavigator('Mozilla/5.0 (Windows NT 10.0; Win64; x64)', 'Win32')

  assert.equal(windowsExternalPlayer(), 'MPV')
  assert.equal(setWindowsExternalPlayer('PotPlayer'), true)
  assert.equal(windowsExternalPlayer(), 'PotPlayer')
  assert.equal(externalPlayerName(), 'PotPlayer')
  assert.equal(externalPlayerPlayLabel(), '使用 PotPlayer 播放')

  const resolved = await resolveExternalPlayerURL(3, 'ABP-001')
  assert.equal(
    resolved.url,
    `miyabi-potplayer://play?u=${encodeURIComponent(withSub.video_url)}&s=${encodeURIComponent(withSub.subtitle_url)}`
  )
  assert.deepEqual(resolved, { url: potPlayerURL(withSub), player: 'PotPlayer' })

  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('launchExternalPlayer opens the deep link or copies the stream URL', async () => {
  const location = { origin: 'http://miyabi.test', href: '' }
  vi.stubGlobal('window', { location })
  vi.spyOn(globalThis, 'fetch').mockImplementation(async () => new Response(JSON.stringify(link)))
  const writeText = vi.fn(async (_text: string) => {})
  vi.stubGlobal('navigator', {
    userAgent: 'Mozilla/5.0 (Linux; Android 14; Pixel 8)',
    clipboard: { writeText }
  })

  await launchExternalPlayer(3, 'ABP-001')
  assert.equal(location.href, senPlayerURL(link, 'ABP-001'))

  vi.stubGlobal('navigator', {
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64)',
    clipboard: { writeText }
  })
  await launchExternalPlayer(3, 'ABP-001')
  assert.equal(writeText.mock.calls.length, 1)
  assert.equal(writeText.mock.calls[0]![0], link.video_url)

  vi.restoreAllMocks()
})
